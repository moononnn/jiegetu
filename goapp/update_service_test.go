package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goapp/internal/settings"
)

// newUpdateShell 造一个带隔离配置文件的壳，update.json 就跟 settings.json 放一起。
func newUpdateShell(t *testing.T) *webShell {
	t.Helper()
	file := filepath.Join(t.TempDir(), "settings.json")
	state := settings.Defaults()
	if err := settings.Save(file, state); err != nil {
		t.Fatal(err)
	}
	return &webShell{profile: &previewProfile{file: file, state: state}}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return fn(request) }

func stubUpdateFetch(t *testing.T, fetch func() (releaseInfo, error)) *[]string {
	t.Helper()
	oldFetch, oldNotify := fetchLatestGoRelease, notifyUpdateAvailable
	notified := &[]string{}
	fetchLatestGoRelease = fetch
	notifyUpdateAvailable = func(_ *webShell, version string) { *notified = append(*notified, version) }
	t.Cleanup(func() {
		fetchLatestGoRelease, notifyUpdateAvailable = oldFetch, oldNotify
	})
	return notified
}

func TestVersionIsNewer(t *testing.T) {
	cases := []struct {
		candidate string
		current   string
		want      bool
	}{
		{"0.97.1", "0.97.0", true},
		{"0.97.1", "0.97.1", false},
		{"0.97.9", "0.98.0", false},
		{"v0.98.0", "v0.97.0", true},
		{"0.10.0", "0.9.9", true},
		{"0.98.0", "0.98.0-dev.1", true},
		{"0.98.0-dev.1", "0.98.0", false},
		{"0.98.0-dev.2", "0.98.0-dev.1", true},
		{"1.0.0-rc.1", "1.0.0", false},
		{"1.0.0-rc.2", "1.0.0-rc.10", false},
		{"9.9.9", "", false},
		{"bad", "0.97.0", false},
	}
	for _, tc := range cases {
		if got := versionIsNewer(tc.candidate, tc.current); got != tc.want {
			t.Errorf("versionIsNewer(%q, %q) = %v, want %v", tc.candidate, tc.current, got, tc.want)
		}
	}
}

func TestReleaseTagFromURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/moononnn/jiegetu/releases/tag/v0.98.0":  "v0.98.0",
		"https://github.com/moononnn/jiegetu/releases/tag/v0.98.0/": "v0.98.0",
		"https://github.com/moononnn/jiegetu/releases":              "",
		"http://github.com/moononnn/jiegetu/releases/tag/v0.98.0":   "",
		"https://example.com/moononnn/jiegetu/releases/tag/v0.98.0": "",
	}
	for href, want := range cases {
		if got := releaseTagFromURL(href); got != want {
			t.Errorf("releaseTagFromURL(%q) = %q, want %q", href, got, want)
		}
	}
}

const testAtomFeed = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry><title>v0.98.1 · Electron</title><link rel="alternate" type="text/html" href="https://github.com/moononnn/jiegetu/releases/tag/v0.98.1"/></entry>
  <entry><title>v0.98.0 · 截个图</title><link rel="alternate" type="text/html" href="https://github.com/moononnn/jiegetu/releases/tag/v0.98.0"/></entry>
  <entry><title>v0.97.0</title><link rel="alternate" type="text/html" href="https://github.com/moononnn/jiegetu/releases/tag/v0.97.0"/></entry>
</feed>`

func TestFetchLatestGoReleaseFromGitHub(t *testing.T) {
	oldClient, oldVersion := updateHTTPClient, appVersion
	t.Cleanup(func() { updateHTTPClient, appVersion = oldClient, oldVersion })
	appVersion = "0.97.0"

	var requested []string
	updateHTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requested = append(requested, request.URL.String())
		if request.Header.Get("User-Agent") == "" {
			t.Error("请求要带 User-Agent")
		}
		body := ""
		switch request.URL.String() {
		case updateReleasesFeed:
			body = testAtomFeed
		case updateExpandedAssets + "v0.98.1":
			body = `<a href="/moononnn/jiegetu/releases/download/v0.98.1/Jiegetu-0.98.1-Setup-x64.exe">Jiegetu-0.98.1-Setup-x64.exe</a>`
		case updateExpandedAssets + "v0.98.0":
			body = `<a href="/moononnn/jiegetu/releases/download/v0.98.0/Jiegetu-0.98.0-Portable-x64.zip">Jiegetu-0.98.0-Portable-x64.zip</a><a href="/moononnn/jiegetu/releases/download/v0.98.0/Jiegetu-0.98.0-Setup-x64.exe">Jiegetu-0.98.0-Setup-x64.exe</a>`
		default:
			t.Fatalf("不该请求 %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	got, err := fetchLatestGoReleaseFromGitHub()
	if err != nil || got.Version != "0.98.0" || got.URL != "https://github.com/moononnn/jiegetu/releases/tag/v0.98.0" {
		t.Fatalf("got %+v err %v", got, err)
	}
	want := []string{updateReleasesFeed, updateExpandedAssets + "v0.98.1", updateExpandedAssets + "v0.98.0"}
	if strings.Join(requested, "\n") != strings.Join(want, "\n") {
		t.Fatalf("请求顺序 = %v\nwant %v", requested, want)
	}
}

func TestFetchLatestGoReleaseSkipsElectronOnly(t *testing.T) {
	oldClient, oldVersion := updateHTTPClient, appVersion
	t.Cleanup(func() { updateHTTPClient, appVersion = oldClient, oldVersion })
	appVersion = "0.97.0"

	updateHTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body := ""
		switch request.URL.String() {
		case updateReleasesFeed:
			body = `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><entry><link rel="alternate" href="https://github.com/moononnn/jiegetu/releases/tag/v0.97.1"/></entry><entry><link rel="alternate" href="https://github.com/moononnn/jiegetu/releases/tag/v0.97.0"/></entry></feed>`
		case updateExpandedAssets + "v0.97.1":
			body = `<a href="/moononnn/jiegetu/releases/download/v0.97.1/Jiegetu-0.97.1-Setup-x64.exe">Jiegetu-0.97.1-Setup-x64.exe</a><a href="/moononnn/jiegetu/releases/download/v0.97.1/Jiegetu-0.97.1-Portable-x64.exe">Jiegetu-0.97.1-Portable-x64.exe</a>`
		default:
			t.Fatalf("不该请求 %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	got, err := fetchLatestGoReleaseFromGitHub()
	if err != nil || got.Version != "" {
		t.Fatalf("只有 Electron 发布时不该报更新：%+v err %v", got, err)
	}
}

func TestFetchLatestGoReleaseErrors(t *testing.T) {
	oldClient := updateHTTPClient
	t.Cleanup(func() { updateHTTPClient = oldClient })

	updateHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	if _, err := fetchLatestGoReleaseFromGitHub(); err == nil || !strings.Contains(err.Error(), "限制") {
		t.Fatalf("403 应提示限流：%v", err)
	}

	updateHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	})}
	if _, err := fetchLatestGoReleaseFromGitHub(); err == nil || !strings.Contains(err.Error(), "连不上 GitHub") {
		t.Fatalf("网络错误应转成人话：%v", err)
	}
}

func TestCheckForUpdateStoresAvailableVersion(t *testing.T) {
	oldVersion := appVersion
	t.Cleanup(func() { appVersion = oldVersion })
	appVersion = "0.97.0"

	shell := newUpdateShell(t)
	notified := stubUpdateFetch(t, func() (releaseInfo, error) {
		return releaseInfo{Version: "0.98.0", URL: "https://github.com/moononnn/jiegetu/releases/tag/v0.98.0"}, nil
	})

	shell.checkForUpdate(false)
	summary := shell.updateSummary()
	if !summary.Available || summary.LatestVersion != "0.98.0" || summary.CurrentVersion != "0.97.0" || summary.Checking {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.CheckedAt == 0 || summary.Error != "" || summary.Dismissed {
		t.Fatalf("summary = %+v", summary)
	}
	if len(*notified) != 0 {
		t.Fatalf("手动检查不该弹系统通知：%v", *notified)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(shell.profile.file), updateRecordName))
	if err != nil || !strings.Contains(string(data), `"latestVersion": "0.98.0"`) {
		t.Fatalf("update.json 没落盘：%q err=%v", data, err)
	}

	// 自动检查同一个新版本只通知一次。
	shell.checkForUpdate(true)
	shell.checkForUpdate(true)
	if len(*notified) != 1 || (*notified)[0] != "0.98.0" {
		t.Fatalf("自动通知次数 = %v", *notified)
	}
}

func TestCheckForUpdateUpToDateAndError(t *testing.T) {
	oldVersion := appVersion
	t.Cleanup(func() { appVersion = oldVersion })
	appVersion = "0.98.0"

	shell := newUpdateShell(t)
	stubUpdateFetch(t, func() (releaseInfo, error) { return releaseInfo{Version: "0.98.0"}, nil })
	shell.checkForUpdate(false)
	summary := shell.updateSummary()
	if summary.Available || summary.CheckedAt == 0 || summary.Error != "" {
		t.Fatalf("同版本不该报更新：%+v", summary)
	}

	// 没找到任何正式版发布也是「已是最新」，不是错误。
	stubUpdateFetch(t, func() (releaseInfo, error) { return releaseInfo{}, nil })
	shell.checkForUpdate(false)
	summary = shell.updateSummary()
	if summary.Available || summary.CheckedAt == 0 || summary.Error != "" || summary.LatestVersion != "" {
		t.Fatalf("没有正式版发布时状态不对：%+v", summary)
	}

	stubUpdateFetch(t, func() (releaseInfo, error) {
		return releaseInfo{}, errors.New("连不上 GitHub，检查一下网络再试")
	})
	shell.checkForUpdate(false)
	summary = shell.updateSummary()
	if summary.Available || summary.Error != "连不上 GitHub，检查一下网络再试" || summary.Checking {
		t.Fatalf("失败状态不对：%+v", summary)
	}
}

func TestDismissUpdateUntilManualCheck(t *testing.T) {
	oldVersion := appVersion
	t.Cleanup(func() { appVersion = oldVersion })
	appVersion = "0.97.0"

	shell := newUpdateShell(t)
	stubUpdateFetch(t, func() (releaseInfo, error) {
		return releaseInfo{Version: "0.98.0", URL: "https://github.com/moononnn/jiegetu/releases/tag/v0.98.0"}, nil
	})
	shell.checkForUpdate(false)

	svc := &shotService{shell: shell}
	svc.DismissUpdate()
	summary := shell.updateSummary()
	if !summary.Available || !summary.Dismissed {
		t.Fatalf("暂不之后应保留新版本信息并收起横幅：%+v", summary)
	}
	// 手动再点检查更新，把「暂不」清掉，横幅重新出来。
	shell.checkForUpdate(false)
	if summary = shell.updateSummary(); summary.Dismissed {
		t.Fatalf("手动检查后不该还压着横幅：%+v", summary)
	}
}

func TestSetAutoCheckUpdatePersists(t *testing.T) {
	shell := newUpdateShell(t)
	svc := &shotService{shell: shell}
	if summary := shell.updateSummary(); !summary.AutoCheck {
		t.Fatal("默认应自动检查更新")
	}
	if _, err := svc.SetAutoCheckUpdate(false); err != nil {
		t.Fatal(err)
	}
	if summary := shell.updateSummary(); summary.AutoCheck {
		t.Fatal("关掉后状态仍开着")
	}
	reloaded := &webShell{profile: &previewProfile{file: shell.profile.file, state: shell.profile.state}}
	if summary := reloaded.updateSummary(); summary.AutoCheck {
		t.Fatal("自动检查开关没有落盘")
	}
	if _, err := svc.SetAutoCheckUpdate(true); err != nil {
		t.Fatal(err)
	}
	if summary := shell.updateSummary(); !summary.AutoCheck {
		t.Fatal("重新打开失败")
	}
}

func TestUpdateAutoCheckDue(t *testing.T) {
	shell := newUpdateShell(t)
	now := time.Now()
	if !shell.updateAutoCheckDue(now) {
		t.Fatal("首次应检查")
	}
	shell.updateMu.Lock()
	record := shell.updateRecord
	record.LastAttemptAt = now.UnixMilli()
	shell.updateRecord = record
	shell.updateMu.Unlock()
	if shell.updateAutoCheckDue(now.Add(23 * time.Hour)) {
		t.Fatal("一天内不该重复检查")
	}
	if !shell.updateAutoCheckDue(now.Add(25 * time.Hour)) {
		t.Fatal("过了一天应重新检查")
	}
	if err := shell.setAutoCheck(false); err != nil {
		t.Fatal(err)
	}
	if shell.updateAutoCheckDue(now.Add(48 * time.Hour)) {
		t.Fatal("关掉自动检查后不该检查")
	}
}

func TestOpenIssuesAndUpdatePage(t *testing.T) {
	oldOpen := openExternalURL
	t.Cleanup(func() { openExternalURL = oldOpen })
	var opened []string
	openExternalURL = func(target string) error { opened = append(opened, target); return nil }

	shell := newUpdateShell(t)
	svc := &shotService{shell: shell}
	if err := svc.OpenIssues(); err != nil {
		t.Fatal(err)
	}
	if err := svc.OpenRepo(); err != nil {
		t.Fatal(err)
	}
	shell.updateMu.Lock()
	shell.ensureUpdateLoadedLocked()
	record := shell.updateRecord
	record.LatestURL = "https://github.com/moononnn/jiegetu/releases/tag/v0.98.0"
	shell.updateRecord = record
	shell.updateMu.Unlock()
	if err := svc.OpenUpdatePage(); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 3 || opened[0] != feedbackPage || opened[1] != repoPage || opened[2] != "https://github.com/moononnn/jiegetu/releases/tag/v0.98.0" {
		t.Fatalf("打开的地址 = %v", opened)
	}
}

func TestAppVersionMatchesPackageJSON(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "package.json"))
	if err != nil {
		t.Skip("不在仓库目录里，跳过对账")
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatal(err)
	}
	if appVersion != pkg.Version {
		t.Fatalf("appVersion = %q，package.json = %q；两边要一致", appVersion, pkg.Version)
	}
}
