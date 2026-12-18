package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// AppExeName 是 Go 版主程序，必须在清单里。
	AppExeName = "截个图.exe"
	// MarkerName 是安装记号信封，必须在清单里；内容由 installer 写死。
	MarkerName = "jiegetu-go.installed"
	// MarkerContent 是安装记号的精确内容（ASCII + CRLF）。
	MarkerContent = "jiegetu-go-installed-v1\r\n"
	// RendererIndexHTML 是前端入口，必须在清单里。
	RendererIndexHTML = "renderer/index.html"
	// UninstallFileName 由 NSIS WriteUninstaller 在安装时生成，清单里不会有它，
	// 但 stage 里必须有一个非空的它。
	UninstallFileName = "Uninstall 截个图.exe"

	sha256HexLen    = 64
	maxManifestSize = 8 << 20
	maxPathSegment  = 255
)

// requiredEntries 是清单必须包含的条目。
var requiredEntries = []string{AppExeName, MarkerName, RendererIndexHTML}

// reservedDeviceNames 是 Windows 不接受的文件名主干（带扩展名也不接受）。
var reservedDeviceNames = func() map[string]bool {
	names := []string{"con", "prn", "aux", "nul"}
	for i := 0; i <= 9; i++ {
		names = append(names, fmt.Sprintf("com%d", i), fmt.Sprintf("lpt%d", i))
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	// Windows 也保留 COM¹/²/³ 这类上标形式，按同义处理。
	set["com¹"] = true
	set["com²"] = true
	set["com³"] = true
	set["lpt¹"] = true
	set["lpt²"] = true
	set["lpt³"] = true
	return set
}()

// manifestEntry 是清单里的一条记录，路径一律用 / 分隔。
type manifestEntry struct {
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
}

// manifestSet 是按小写路径索引的清单，用于大小写不敏感地查重与对账。
type manifestSet struct {
	list    []manifestEntry
	byLower map[string]manifestEntry
}

// verify 执行整轮只读校验。stageDir 与 manifestPath 必须是绝对路径。
func verify(stageDirArg, manifestPathArg, manifestDigestArg string) error {
	if !filepath.IsAbs(stageDirArg) {
		return fmt.Errorf("stage 目录必须是绝对路径：%q", stageDirArg)
	}
	if !filepath.IsAbs(manifestPathArg) {
		return fmt.Errorf("清单必须是绝对路径：%q", manifestPathArg)
	}
	stageDir := filepath.Clean(stageDirArg)
	manifestPath := filepath.Clean(manifestPathArg)

	stageInfo, err := os.Lstat(stageDir)
	if err != nil {
		return fmt.Errorf("读不到 stage 目录 %s：%w", stageDir, err)
	}
	// stage 自身与所有祖先（到盘符根）都不允许是链接/重解析点。
	// 先判重解析点：目录联结在 Lstat 里不算普通目录，先报真实原因才不误导。
	if err := checkNoReparseChain(stageDir); err != nil {
		return err
	}
	if !stageInfo.IsDir() {
		return fmt.Errorf("stage 不是目录：%s", stageDir)
	}

	data, err := readManifestFile(manifestPath)
	if err != nil {
		return err
	}
	wantDigest, err := normalizeDigest(manifestDigestArg)
	if err != nil {
		return fmt.Errorf("manifestSha256 参数不合规：%w", err)
	}
	gotDigest := sha256Hex(data)
	if gotDigest != wantDigest {
		return fmt.Errorf("清单文件 sha256 不符：期望 %s，实际 %s", wantDigest, gotDigest)
	}

	set, err := parseManifest(data)
	if err != nil {
		return err
	}
	for _, required := range requiredEntries {
		if _, ok := set.byLower[strings.ToLower(required)]; !ok {
			return fmt.Errorf("清单缺少必需项：%s", required)
		}
		if entry := set.byLower[strings.ToLower(required)]; entry.Path != required {
			return fmt.Errorf("清单必需项大小写不符：应为 %q，实际 %q", required, entry.Path)
		}
	}
	return compareStage(stageDir, set)
}

// readManifestFile 读入清单原始字节，只接受普通、非空、非链接的本地文件。
func readManifestFile(path string) ([]byte, error) {
	if err := checkNoReparse(path); err != nil {
		return nil, fmt.Errorf("清单文件不可用：%w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("读不到清单文件 %s：%w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("清单不是普通文件：%s", path)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("清单是空文件：%s", path)
	}
	if info.Size() > maxManifestSize {
		return nil, fmt.Errorf("清单过大（%d 字节，上限 %d）：%s", info.Size(), maxManifestSize, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取清单失败 %s：%w", path, err)
	}
	return data, nil
}

// parseManifest 校验清单格式：UTF-8 无 BOM 的 JSON 数组，路径一律用 /。
func parseManifest(data []byte) (*manifestSet, error) {
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		return nil, fmt.Errorf("清单不能带 UTF-8 BOM")
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("清单不是合法 UTF-8")
	}
	var raw []manifestEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("清单不是合法的 JSON 数组：%w", err)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("清单是空数组")
	}
	set := &manifestSet{
		list:    make([]manifestEntry, 0, len(raw)),
		byLower: make(map[string]manifestEntry, len(raw)),
	}
	for i, item := range raw {
		if err := validateManifestPath(item.Path); err != nil {
			return nil, fmt.Errorf("清单第 %d 项路径不合规：%w", i+1, err)
		}
		digest, err := normalizeDigest(item.Sha256)
		if err != nil {
			return nil, fmt.Errorf("清单第 %d 项（%s）的 sha256 不合规：%w", i+1, item.Path, err)
		}
		entry := manifestEntry{Path: item.Path, Sha256: digest}
		key := strings.ToLower(entry.Path)
		if prev, dup := set.byLower[key]; dup {
			return nil, fmt.Errorf("清单里大小写重名：%s 与 %s", prev.Path, entry.Path)
		}
		set.byLower[key] = entry
		set.list = append(set.list, entry)
	}
	return set, nil
}

// validateManifestPath 拒绝穿越、反斜杠、绝对路径、ADS、Windows 不规范名字。
func validateManifestPath(p string) error {
	if p == "" {
		return fmt.Errorf("路径为空")
	}
	if strings.ContainsRune(p, '\\') {
		return fmt.Errorf("不能含反斜杠：%q", p)
	}
	if strings.ContainsRune(p, ':') {
		return fmt.Errorf("不能含冒号（盘符或备用数据流）：%q", p)
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("不能是绝对路径：%q", p)
	}
	if strings.HasSuffix(p, "/") {
		return fmt.Errorf("不能以 / 结尾：%q", p)
	}
	for _, segment := range strings.Split(p, "/") {
		if err := validatePathSegment(segment, p); err != nil {
			return err
		}
	}
	return nil
}

func validatePathSegment(segment, full string) error {
	if segment == "" {
		return fmt.Errorf("含空路径段：%q", full)
	}
	if segment == "." || segment == ".." {
		return fmt.Errorf("含 . 或 .. 路径段：%q", full)
	}
	if len(segment) > maxPathSegment {
		return fmt.Errorf("路径段过长（%d 字节，上限 %d）：%q", len(segment), maxPathSegment, segment)
	}
	if trimmed := strings.Trim(segment, " "); trimmed != segment {
		return fmt.Errorf("路径段首尾不能有空格：%q", segment)
	}
	if strings.HasSuffix(segment, ".") {
		return fmt.Errorf("路径段不能以点结尾：%q", segment)
	}
	for _, r := range segment {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("路径段含控制字符：%q", segment)
		}
	}
	if strings.ContainsAny(segment, `<>"|?*`) {
		return fmt.Errorf("路径段含 Windows 不允许的字符：%q", segment)
	}
	base := segment
	if i := strings.IndexByte(segment, '.'); i >= 0 {
		base = segment[:i]
	}
	if reservedDeviceNames[strings.ToLower(base)] {
		return fmt.Errorf("路径段用了 Windows 保留名：%q", segment)
	}
	return nil
}

// normalizeDigest 校验 64 位十六进制摘要，统一成小写返回。
func normalizeDigest(s string) (string, error) {
	if len(s) != sha256HexLen {
		return "", fmt.Errorf("需要 %d 位十六进制，实际 %d 位：%q", sha256HexLen, len(s), s)
	}
	lower := strings.ToLower(s)
	if _, err := hex.DecodeString(lower); err != nil {
		return "", fmt.Errorf("含非十六进制字符：%q", s)
	}
	return lower, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fileSHA256 流式读取文件摘要，只读打开，不修改任何东西。
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkNoReparseChain 从 path 一路向上检查到盘符根，任何一级是重解析点都拒绝。
func checkNoReparseChain(path string) error {
	for current := path; ; {
		if err := checkNoReparse(current); err != nil {
			return err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		current = parent
	}
}

func checkNoReparse(path string) error {
	reparse, err := isReparsePoint(path)
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("不允许链接/重解析点：%s", path)
	}
	return nil
}

// compareStage 走完整棵 stage 树，与清单一一对账并核对内容。
func compareStage(stageDir string, set *manifestSet) error {
	uninstallKey := strings.ToLower(UninstallFileName)

	disk := make(map[string]string, len(set.list)+1)
	var uninstallPath string
	err := walkStage(stageDir, func(rel, full string) error {
		key := strings.ToLower(rel)
		if prev, dup := disk[key]; dup {
			return fmt.Errorf("stage 里存在大小写重名的文件：%s 与 %s", prev, rel)
		}
		disk[key] = rel
		if key == uninstallKey {
			uninstallPath = full
		}
		return nil
	})
	if err != nil {
		return err
	}

	if uninstallPath == "" {
		return fmt.Errorf("stage 里缺少 NSIS 生成的卸载器：%s", UninstallFileName)
	}
	uninstallInfo, err := os.Lstat(uninstallPath)
	if err != nil {
		return fmt.Errorf("读不到卸载器 %s：%w", UninstallFileName, err)
	}
	if !uninstallInfo.Mode().IsRegular() {
		return fmt.Errorf("卸载器不是普通文件：%s", UninstallFileName)
	}
	if uninstallInfo.Size() == 0 {
		return fmt.Errorf("卸载器是空文件：%s", UninstallFileName)
	}

	// 磁盘上的每个文件都要在清单里（卸载器是唯一例外）。
	for _, key := range sortedKeys(disk) {
		if key == uninstallKey {
			continue
		}
		rel := disk[key]
		entry, ok := set.byLower[key]
		if !ok {
			return fmt.Errorf("stage 里有多余文件（清单里没有）：%s", rel)
		}
		if entry.Path != rel {
			return fmt.Errorf("清单与磁盘大小写不一致：清单 %q，磁盘 %q", entry.Path, rel)
		}
	}
	// 清单里的每一条都要在磁盘上。
	for _, entry := range set.list {
		if _, ok := disk[strings.ToLower(entry.Path)]; !ok {
			return fmt.Errorf("清单里的文件在 stage 里不存在：%s", entry.Path)
		}
	}
	// 核心文件不能是空壳：hash 一致也挡不住 0 字节的假安装。
	for _, required := range requiredEntries {
		info, err := os.Lstat(filepath.Join(stageDir, required))
		if err != nil {
			return fmt.Errorf("读不到必需文件 %s：%w", required, err)
		}
		if info.Size() == 0 {
			return fmt.Errorf("必需文件是空文件：%s", required)
		}
	}
	// 逐条核对内容摘要。
	for _, entry := range set.list {
		full := filepath.Join(stageDir, filepath.FromSlash(entry.Path))
		got, err := fileSHA256(full)
		if err != nil {
			return fmt.Errorf("读取文件失败 %s：%w", entry.Path, err)
		}
		if got != entry.Sha256 {
			return fmt.Errorf("文件 sha256 不符：%s（清单 %s，实际 %s）", entry.Path, entry.Sha256, got)
		}
	}
	// 安装记号内容必须逐字节一致（与 installer/uninstaller 的归属判断同源）。
	marker, err := os.ReadFile(filepath.Join(stageDir, MarkerName))
	if err != nil {
		return fmt.Errorf("读不到安装记号 %s：%w", MarkerName, err)
	}
	if string(marker) != MarkerContent {
		return fmt.Errorf("安装记号内容不符：%s 应为 %q，实际 %q", MarkerName, MarkerContent, string(marker))
	}
	return nil
}

// walkStage 递归遍历 stage，把每个普通文件交给 visit（相对路径用 / 分隔）。
func walkStage(root string, visit func(rel, full string) error) error {
	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("读取目录失败 %s：%w", dir, err)
		}
		for _, entry := range entries {
			rel := entry.Name()
			if prefix != "" {
				rel = prefix + "/" + entry.Name()
			}
			full := filepath.Join(dir, entry.Name())
			if err := checkNoReparse(full); err != nil {
				return err
			}
			if entry.IsDir() {
				if err := walk(full, rel); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("stage 里不是普通文件：%s", rel)
			}
			if err := visit(rel, full); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, "")
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
