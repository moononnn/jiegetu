package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// 检查更新与反馈：设置页的「检查更新」「反馈」按钮，以及后台每天一次自动检查。
// 0.98.0 起公开仓库里既有旧 Electron 版的发布，也有现在的正式版：旧 Electron 版的免安装包是
// *-Portable-x64.exe，现在的是 *-Portable-x64.zip，按这个认出正式版的发布，不把旧 Electron 包当更新。

// appVersion 是当前运行的版本号。默认值跟仓库 package.json 的 version 保持一致
// （update_service_test.go 会核对）；打包时 build-portable.ps1 用 -X main.appVersion=...
// 把同一个号注入进来。
var appVersion = "0.101.0"

const (
	// 不用 GitHub API：匿名调用每小时只有 60 次，挂共享代理时经常被同一个出口 IP 耗光（实测 403）。
	// 走公开的 releases.atom 和资产列表片段，不占 API 配额。
	updateReleasesFeed   = "https://github.com/moononnn/jiegetu/releases.atom"
	updateExpandedAssets = "https://github.com/moononnn/jiegetu/releases/expanded_assets/"
	updateReleasePage    = "https://github.com/moononnn/jiegetu/releases"
	feedbackPage         = "https://github.com/moononnn/jiegetu/issues"
	repoPage             = "https://github.com/moononnn/jiegetu"
	updateCheckInterval  = 24 * time.Hour
	updateStartupDelay   = 5 * time.Second
	updatePollEvery      = 30 * time.Minute
	updateRecordName     = "update.json"
)

var (
	updateHTTPClient      = &http.Client{Timeout: 10 * time.Second}
	openExternalURL       = func(target string) error { return mygo.Shell.OpenExternal(target) }
	fetchLatestGoRelease  = fetchLatestGoReleaseFromGitHub
	notifyUpdateAvailable = func(shell *webShell, version string) { shell.showUpdateNotification(version) }
)

// updateRecord 是落在配置目录 update.json 里的小账本。
type updateRecord struct {
	AutoCheckOff     bool   `json:"autoCheckOff,omitempty"`
	LastAttemptAt    int64  `json:"lastAttemptAt,omitempty"`
	LastCheckedAt    int64  `json:"lastCheckedAt,omitempty"`
	LatestVersion    string `json:"latestVersion,omitempty"`
	LatestURL        string `json:"latestUrl,omitempty"`
	DismissedVersion string `json:"dismissedVersion,omitempty"`
	NotifiedVersion  string `json:"notifiedVersion,omitempty"`
}

// updateSummary 是设置页要的检查更新状态。
type updateSummary struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion,omitempty"`
	ReleaseURL     string `json:"releaseUrl,omitempty"`
	Available      bool   `json:"available"`
	Dismissed      bool   `json:"dismissed,omitempty"`
	Checking       bool   `json:"checking"`
	AutoCheck      bool   `json:"autoCheck"`
	CheckedAt      int64  `json:"checkedAt,omitempty"`
	Error          string `json:"error,omitempty"`
}

type releaseInfo struct {
	Version string
	URL     string
}

// atomFeed 只取 releases.atom 里每条发布的链接与标题。
type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title string `xml:"title"`
	Link  struct {
		Href string `xml:"href,attr"`
	} `xml:"link"`
}

// —— 小账本 ——

func (s *webShell) updateRecordFile() string {
	if s.profile == nil || s.profile.file == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.profile.file), updateRecordName)
}

// ensureUpdateLoadedLocked 第一次用到时读盘；坏文件按空记录处理，不影响启动。
func (s *webShell) ensureUpdateLoadedLocked() {
	if s.updateLoaded {
		return
	}
	s.updateLoaded = true
	file := s.updateRecordFile()
	if file == "" {
		return
	}
	data, err := os.ReadFile(file)
	if err != nil || len(data) == 0 {
		return
	}
	var record updateRecord
	if json.Unmarshal(data, &record) != nil {
		return
	}
	if !strings.HasPrefix(record.LatestURL, "https://github.com/") {
		record.LatestURL = ""
	}
	s.updateRecord = record
}

// saveUpdateRecord 写到 settings.json 旁边的 update.json；调用方不持锁。
func (s *webShell) saveUpdateRecord(record updateRecord) error {
	file := s.updateRecordFile()
	if file == "" {
		return nil
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	directory := filepath.Dir(file)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("创建配置目录失败：%w", err)
	}
	temp, err := os.CreateTemp(directory, "."+updateRecordName+".*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = temp.Close()
			_ = os.Remove(name)
		}
	}()
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, file); err != nil {
		return err
	}
	committed = true
	return nil
}

// —— 状态 ——

func (s *webShell) updateSummary() updateSummary {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.ensureUpdateLoadedLocked()
	record := s.updateRecord
	summary := updateSummary{
		CurrentVersion: appVersion,
		AutoCheck:      !record.AutoCheckOff,
		Checking:       s.updateChecking,
		CheckedAt:      record.LastCheckedAt,
		Error:          s.updateLastErr,
	}
	if record.LatestVersion != "" {
		summary.LatestVersion = record.LatestVersion
		summary.ReleaseURL = record.LatestURL
		summary.Available = versionIsNewer(record.LatestVersion, appVersion)
		summary.Dismissed = summary.Available && record.DismissedVersion == record.LatestVersion
	}
	return summary
}

func (s *webShell) pushUpdateStatus() {
	s.postToMain(func() { s.emitStatus() })
}

// checkForUpdate 去 GitHub 看有没有新版本。auto 为 true 时是后台自动检查，
// 新版本第一次被自动发现会弹系统通知；manual 为 false 时由「检查更新」按钮触发，
// 清掉「暂不」，把提醒横幅重新亮出来。一次只跑一轮，并发的调用直接返回。
func (s *webShell) checkForUpdate(auto bool) {
	s.updateMu.Lock()
	s.ensureUpdateLoadedLocked()
	if s.updateChecking {
		s.updateMu.Unlock()
		return
	}
	s.updateChecking = true
	s.updateMu.Unlock()
	s.pushUpdateStatus()

	info, err := fetchLatestGoRelease()
	now := time.Now().UnixMilli()

	s.updateMu.Lock()
	s.updateChecking = false
	record := s.updateRecord
	record.LastAttemptAt = now
	notifyVersion := ""
	if err != nil {
		s.updateLastErr = err.Error()
		diag.Record("update-check", map[string]any{"ok": false, "error": err.Error()})
	} else {
		s.updateLastErr = ""
		diag.Record("update-check", map[string]any{"ok": true, "version": info.Version})
		record.LastCheckedAt = now
		record.LatestVersion = info.Version
		record.LatestURL = info.URL
		available := info.Version != "" && versionIsNewer(info.Version, appVersion)
		if available && !auto {
			record.DismissedVersion = ""
		}
		if auto && available && record.DismissedVersion != info.Version && record.NotifiedVersion != info.Version {
			notifyVersion = info.Version
			record.NotifiedVersion = info.Version
		}
	}
	// 写盘失败不影响这次结果，只是重启后记不住。
	_ = s.saveUpdateRecord(record)
	s.updateRecord = record
	s.updateMu.Unlock()
	s.pushUpdateStatus()
	if notifyVersion != "" {
		notifyUpdateAvailable(s, notifyVersion)
	}
}

func (s *webShell) setAutoCheck(enabled bool) error {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.ensureUpdateLoadedLocked()
	next := s.updateRecord
	next.AutoCheckOff = !enabled
	if err := s.saveUpdateRecord(next); err != nil {
		return err
	}
	s.updateRecord = next
	return nil
}

func (s *webShell) dismissUpdatePrompt() {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.ensureUpdateLoadedLocked()
	record := s.updateRecord
	if record.LatestVersion == "" || !versionIsNewer(record.LatestVersion, appVersion) {
		return
	}
	next := record
	next.DismissedVersion = record.LatestVersion
	_ = s.saveUpdateRecord(next)
	s.updateRecord = next
}

func (s *webShell) updateReleaseURL() string {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.ensureUpdateLoadedLocked()
	if s.updateRecord.LatestURL != "" {
		return s.updateRecord.LatestURL
	}
	return updateReleasePage
}

// —— 自动检查 ——

// watchUpdates 后台每天检查一次有没有新版本；返回的函数收掉 goroutine。
func (s *webShell) watchUpdates() func() {
	stop := make(chan struct{})
	go func() {
		timer := time.NewTimer(updateStartupDelay)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
				if s.updateAutoCheckDue(time.Now()) {
					s.checkForUpdate(true)
				}
				timer.Reset(updatePollEvery)
			}
		}
	}()
	var once bool
	return func() {
		if once {
			return
		}
		once = true
		close(stop)
	}
}

func (s *webShell) updateAutoCheckDue(now time.Time) bool {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.ensureUpdateLoadedLocked()
	record := s.updateRecord
	if record.AutoCheckOff {
		return false
	}
	if record.LastAttemptAt <= 0 {
		return true
	}
	return now.UnixMilli()-record.LastAttemptAt >= updateCheckInterval.Milliseconds()
}

// showUpdateNotification 用系统通知提醒有新版本；设置窗开着时页面横幅已经看得见，不再重复弹。
// 点通知或系统不让弹时把设置窗抬出来。
func (s *webShell) showUpdateNotification(version string) {
	visible := false
	mygo.RunOnMain(func() {
		win := s.settingsWindow()
		visible = win != nil && !win.IsDestroyed() && win.IsVisible() && !win.IsMinimized()
	})
	if visible {
		return
	}
	go func() {
		show := s.openSettingsFromNotice
		if err := showSystemNotice("jiegetu-update-"+version, "截个图有新版本", fmt.Sprintf("发现新版本 v%s，要不要升级？", version), show); err != nil {
			show()
		}
	}()
}

// —— 拉 GitHub 发布 ——

func fetchGitHubText(target string) (string, error) {
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return "", errors.New("检查更新没开始成")
	}
	request.Header.Set("User-Agent", "Jiegetu-Update-Check")
	response, err := updateHTTPClient.Do(request)
	if err != nil {
		return "", errors.New("连不上 GitHub，检查一下网络再试")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests {
		return "", errors.New("GitHub 暂时限制了访问，过一会儿再试")
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub 返回了 HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return "", errors.New("没读完 GitHub 的回应，再试一次")
	}
	return string(body), nil
}

// fetchLatestGoReleaseFromGitHub 从新到旧看 releases.atom，遇到比当前新的版本再去看看
// 它的资产列表里有没有现在的免安装包（Jiegetu-…-Portable-x64.zip）；没有就接着看下一条。
func fetchLatestGoReleaseFromGitHub() (releaseInfo, error) {
	feedText, err := fetchGitHubText(updateReleasesFeed)
	if err != nil {
		return releaseInfo{}, err
	}
	var feed atomFeed
	if err := xml.Unmarshal([]byte(feedText), &feed); err != nil {
		return releaseInfo{}, errors.New("GitHub 的发布列表看不懂，可能接口变了")
	}
	for _, entry := range feed.Entries {
		page := strings.TrimSpace(entry.Link.Href)
		tag := releaseTagFromURL(page)
		if tag == "" {
			continue
		}
		version := normalizeVersionTag(tag)
		if !parseVersion(version).ok || !versionIsNewer(version, appVersion) {
			continue
		}
		assets, err := fetchGitHubText(updateExpandedAssets + url.PathEscape(tag))
		if err != nil {
			return releaseInfo{}, err
		}
		if !strings.Contains(strings.ToLower(assets), "portable-x64.zip") {
			continue
		}
		if !strings.HasPrefix(page, "https://github.com/moononnn/jiegetu/releases/") {
			page = updateReleasePage
		}
		return releaseInfo{Version: version, URL: page}, nil
	}
	return releaseInfo{}, nil
}

// releaseTagFromURL 从发布链接 https://github.com/.../releases/tag/v0.98.0 里取出 tag。
func releaseTagFromURL(href string) string {
	parsed, err := url.Parse(href)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" {
		return ""
	}
	const marker = "/releases/tag/"
	index := strings.Index(parsed.Path, marker)
	if index < 0 {
		return ""
	}
	return strings.Trim(parsed.Path[index+len(marker):], "/")
}

// —— 版本号比较 ——

type parsedVersion struct {
	core [3]int
	pre  []string
	ok   bool
}

func normalizeVersionTag(tag string) string {
	value := strings.TrimSpace(tag)
	value = strings.TrimPrefix(value, "v")
	value = strings.TrimPrefix(value, "V")
	return strings.TrimSpace(value)
}

func parseVersion(text string) parsedVersion {
	value := normalizeVersionTag(text)
	if value == "" {
		return parsedVersion{}
	}
	if i := strings.IndexByte(value, '+'); i >= 0 {
		value = value[:i]
	}
	core := value
	var pre []string
	if i := strings.IndexByte(value, '-'); i >= 0 {
		core = value[:i]
		for _, part := range strings.Split(value[i+1:], ".") {
			if part != "" {
				pre = append(pre, strings.ToLower(part))
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return parsedVersion{}
	}
	var out parsedVersion
	for index, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil || number < 0 {
			return parsedVersion{}
		}
		out.core[index] = number
	}
	out.pre = pre
	out.ok = true
	return out
}

func compareVersions(left, right parsedVersion) int {
	for i := 0; i < 3; i++ {
		if left.core[i] != right.core[i] {
			if left.core[i] < right.core[i] {
				return -1
			}
			return 1
		}
	}
	return comparePrerelease(left.pre, right.pre)
}

func comparePrerelease(left, right []string) int {
	if len(left) == 0 && len(right) == 0 {
		return 0
	}
	if len(left) == 0 {
		return 1 // 正式版比带后缀的预发布版新
	}
	if len(right) == 0 {
		return -1
	}
	for i := 0; i < len(left) && i < len(right); i++ {
		leftNumber, leftErr := strconv.Atoi(left[i])
		rightNumber, rightErr := strconv.Atoi(right[i])
		switch {
		case leftErr == nil && rightErr == nil:
			if leftNumber != rightNumber {
				if leftNumber < rightNumber {
					return -1
				}
				return 1
			}
		case leftErr == nil:
			return -1 // 数字段排在字母段前面
		case rightErr == nil:
			return 1
		default:
			if left[i] != right[i] {
				return strings.Compare(left[i], right[i])
			}
		}
	}
	switch {
	case len(left) < len(right):
		return -1
	case len(left) > len(right):
		return 1
	}
	return 0
}

func versionIsNewer(candidate, current string) bool {
	next := parseVersion(candidate)
	now := parseVersion(current)
	if !next.ok || !now.ok {
		return false
	}
	return compareVersions(next, now) > 0
}

// —— 设置页桥方法 ——

// CheckUpdate 立即检查更新；结果放在返回的状态里。
func (svc *shotService) CheckUpdate() shotState {
	svc.shell.checkForUpdate(false)
	return svc.shell.state()
}

// SetAutoCheckUpdate 保存「自动检查更新」开关。
func (svc *shotService) SetAutoCheckUpdate(enabled bool) (shotState, error) {
	shell := svc.shell
	if err := shell.setAutoCheck(enabled); err != nil {
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	return shell.state(), nil
}

// DismissUpdate 记下「暂不升级」，这个版本不再反复弹横幅。
func (svc *shotService) DismissUpdate() shotState {
	svc.shell.dismissUpdatePrompt()
	return svc.shell.state()
}

// OpenUpdatePage 打开新版本的发布页。
func (svc *shotService) OpenUpdatePage() error {
	return openExternalURL(svc.shell.updateReleaseURL())
}

// OpenIssues 打开 GitHub Issues 反馈问题。
func (svc *shotService) OpenIssues() error {
	return openExternalURL(feedbackPage)
}

// OpenRepo 打开 GitHub 仓库主页（星标、源码、更新都在那一页）。
func (svc *shotService) OpenRepo() error {
	return openExternalURL(repoPage)
}
