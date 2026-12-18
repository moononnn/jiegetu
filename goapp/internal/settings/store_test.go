package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func storeTestSettings() Settings {
	state := Defaults()
	state.Hotkey = "Ctrl+Alt+9"
	state.AutoLaunch = true
	state.SaveFolder = `C:\截图\图片`
	state.LastSaveFolder = `D:\另存`
	state.Theme = "dark"
	state.RoundedOutput = true
	state.Clipboard.Enabled = true
	state.Clipboard.Paused = false
	state.Clipboard.Hotkey = "Ctrl+Alt+V"
	state.Clipboard.WallHotkey = "Ctrl+Shift"
	state.Clipboard.PauseFullscreen = false
	state.Clipboard.RetentionDays = 90
	state.Clipboard.MaxHistoryItems = 500
	state.Clipboard.MaxStorageBytes = 1 << 30
	state.Clipboard.ExcludedApps = []string{"Chrome.exe", "WeChat"}
	return state
}

func sameState(left, right Settings) bool {
	if left.Clipboard.ExcludedApps == nil {
		left.Clipboard.ExcludedApps = []string{}
	}
	if right.Clipboard.ExcludedApps == nil {
		right.Clipboard.ExcludedApps = []string{}
	}
	return reflect.DeepEqual(left, right)
}

func withClipboard(state Settings, mutate func(*Clipboard)) Settings {
	mutate(&state.Clipboard)
	return state
}

func tempLeftovers(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("读取目录失败：%v", err)
	}
	var leftovers []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			leftovers = append(leftovers, entry.Name())
		}
	}
	return leftovers
}

func TestSaveLoadRoundTripChinesePath(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "中文目录")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("建中文目录失败：%v", err)
	}
	file := filepath.Join(directory, "settings.json")
	want := storeTestSettings()
	if err := Save(file, want); err != nil {
		t.Fatalf("Save 失败：%v", err)
	}
	got, err := Load(file)
	if err != nil {
		t.Fatalf("Load 失败：%v", err)
	}
	if !sameState(got, want) {
		t.Fatalf("往返不一致：got %+v, want %+v", got, want)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "截图") {
		t.Fatalf("磁盘内容未保留中文路径：%s", raw)
	}
}

func TestLoadMissingFileReturnsDefaultsWithoutWriting(t *testing.T) {
	file := filepath.Join(t.TempDir(), "absent.json")
	got, err := Load(file)
	if err != nil {
		t.Fatalf("缺文件不应报错：%v", err)
	}
	if !sameState(got, Defaults()) {
		t.Fatalf("缺文件应回默认：%+v", got)
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("缺文件不得落盘，stat 结果 %v", err)
	}
}

func TestLoadBadContentKeepsOriginalAndReturnsDefaults(t *testing.T) {
	cases := [][]byte{
		[]byte("{这不是 JSON"),
		[]byte("not json at all"),
		[]byte{0xff, 0xfe, 0x00},
		[]byte(`{"theme":123,"hotkey":"A","clipboard":{"enabled":"yes"}}`),
		{},
	}
	for index, content := range cases {
		t.Run(fmt.Sprintf("case-%d", index), func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "broken.json")
			if err := os.WriteFile(file, content, 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := Load(file)
			if err != nil {
				t.Fatalf("坏文件应走兼容还原、不报错：%v", err)
			}
			if !sameState(got, Defaults()) {
				t.Fatalf("坏文件应回默认：%+v", got)
			}
			after, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(after, content) {
				t.Fatalf("坏文件被改动了：before %q, after %q", content, after)
			}
		})
	}
}

func TestRejectNonAbsolutePaths(t *testing.T) {
	relative := filepath.Base(filepath.Join(t.TempDir(), "relative.json"))
	cwdRelative := "definitely-not-created-settings.json"
	if err := Save(relative, storeTestSettings()); err == nil {
		t.Fatal("相对路径应被拒绝")
	}
	if _, err := os.Stat(relative); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("相对路径保存不得落盘，stat 结果 %v", err)
	}
	if _, err := Load(cwdRelative); err == nil {
		t.Fatal("相对路径读取应被拒绝")
	}
	if err := Save(cwdRelative, storeTestSettings()); err == nil {
		t.Fatal("相对路径应被拒绝（cwd）")
	}
	if _, err := os.Stat(cwdRelative); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("不得在 cwd 落盘，stat 结果 %v", err)
	}
}

func TestSaveInvalidStatePreservesExistingFile(t *testing.T) {
	good := storeTestSettings()
	badStates := []struct {
		name  string
		state Settings
	}{
		{"顶层热键非法", Settings{Hotkey: "A"}},
		{"顶层热键未规范化", func() Settings { s := good; s.Hotkey = "Shift+Ctrl+A"; return s }()},
		{"主题认不得", func() Settings { s := good; s.Theme = "neon"; return s }()},
		{"保存目录相对", func() Settings { s := good; s.SaveFolder = "relative/path"; return s }()},
		{"剪贴板热键单功能键", withClipboard(good, func(c *Clipboard) { c.Hotkey = "F1" })},
		{"便签墙热键单字母", withClipboard(good, func(c *Clipboard) { c.WallHotkey = "A" })},
		{"保留天数不在档位", withClipboard(good, func(c *Clipboard) { c.RetentionDays = 3 })},
		{"条数上限非法", withClipboard(good, func(c *Clipboard) { c.MaxHistoryItems = 999 })},
		{"磁盘上限不在档位", withClipboard(good, func(c *Clipboard) { c.MaxStorageBytes = 3 << 30 })},
		{"排除名单有空项", withClipboard(good, func(c *Clipboard) { c.ExcludedApps = []string{"Chrome.exe", ""} })},
		{"排除名单大小写重复", withClipboard(good, func(c *Clipboard) { c.ExcludedApps = []string{"Chrome.exe", "chrome.EXE"} })},
		{"排除名单有空白", withClipboard(good, func(c *Clipboard) { c.ExcludedApps = []string{" Chrome.exe "} })},
	}
	for _, tc := range badStates {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "settings.json")
			if err := Save(file, good); err != nil {
				t.Fatalf("预置合法设置失败：%v", err)
			}
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := Save(file, tc.state); err == nil {
				t.Fatal("无效状态应被拒绝")
			}
			after, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("无效保存改动了旧文件：before %q, after %q", before, after)
			}
			if leftovers := tempLeftovers(t, filepath.Dir(file)); len(leftovers) != 0 {
				t.Fatalf("无效保存留下临时文件：%v", leftovers)
			}
		})
	}
}

func TestSaveInvalidStateDoesNotCreateFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "new.json")
	if err := Save(file, Settings{Hotkey: "A"}); err == nil {
		t.Fatal("无效状态应被拒绝")
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("无效状态不得创建文件，stat 结果 %v", err)
	}
	if leftovers := tempLeftovers(t, filepath.Dir(file)); len(leftovers) != 0 {
		t.Fatalf("无效状态留下临时文件：%v", leftovers)
	}
}

func TestSaveAcceptsNilAndEmptyExcludedApps(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	nilState := storeTestSettings()
	nilState.Clipboard.ExcludedApps = nil
	if err := Save(file, nilState); err != nil {
		t.Fatalf("nil 排除名单应合法：%v", err)
	}
	first, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if first.Clipboard.ExcludedApps == nil || len(first.Clipboard.ExcludedApps) != 0 {
		t.Fatalf("nil 排除名单应写成空列表：%+v", first.Clipboard.ExcludedApps)
	}
	emptyState := storeTestSettings()
	emptyState.Clipboard.ExcludedApps = []string{}
	if err := Save(file, emptyState); err != nil {
		t.Fatalf("空排除名单应合法：%v", err)
	}
	second, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if !sameState(first, second) {
		t.Fatalf("nil 与空排除名单语义应等价：%+v vs %+v", first, second)
	}
}

func TestSaveDefaultsWithEmptyFolders(t *testing.T) {
	file := filepath.Join(t.TempDir(), "defaults.json")
	want := Defaults()
	if err := Save(file, want); err != nil {
		t.Fatalf("默认状态（含空保存目录）应可写：%v", err)
	}
	got, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if !sameState(got, want) {
		t.Fatalf("默认状态往返不一致：got %+v, want %+v", got, want)
	}
}

func TestSaveOverwriteAndLoad(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	first := Defaults()
	first.Theme = "light"
	if err := Save(file, first); err != nil {
		t.Fatalf("第一次保存失败：%v", err)
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	second := storeTestSettings()
	if err := Save(file, second); err != nil {
		t.Fatalf("覆盖保存失败：%v", err)
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(before, after) {
		t.Fatal("覆盖保存没有改变文件内容")
	}
	got, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if !sameState(got, second) {
		t.Fatalf("覆盖后读回应为新值：got %+v, want %+v", got, second)
	}
	if leftovers := tempLeftovers(t, filepath.Dir(file)); len(leftovers) != 0 {
		t.Fatalf("成功保存留下临时文件：%v", leftovers)
	}
}

func TestSaveRenameFailureCleansTempOnly(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "as-directory")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Save(target, storeTestSettings()); err == nil {
		t.Fatal("目标是目录时保存应失败")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "as-directory" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("失败后目录只剩目标本身，实际：%v", names)
	}
}

func TestSaveMissingDirectoryFailsWithoutCreatingAnything(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	file := filepath.Join(missing, "settings.json")
	if err := Save(file, storeTestSettings()); err == nil {
		t.Fatal("目录不存在时应报错")
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Save 不得创建目录，stat 结果 %v", err)
	}
}

func TestLoadEnforcesSizeLimit(t *testing.T) {
	root := t.TempDir()
	base := []byte(`{"hotkey":"F1"}`)
	padding := strings.Repeat(" ", maxSettingsBytes-len(base))

	exact := filepath.Join(root, "exact.json")
	if err := os.WriteFile(exact, append(append([]byte{}, base...), padding...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(exact); err != nil {
		t.Fatalf("恰好 256KiB 应可读：%v", err)
	}

	over := filepath.Join(root, "over.json")
	content := append(append([]byte{}, base...), padding...)
	content = append(content, ' ')
	before := append([]byte{}, content...)
	if err := os.WriteFile(over, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(over); err == nil {
		t.Fatal("超过 256KiB 应报错")
	}
	after, err := os.ReadFile(over)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("超限读取不得改动文件")
	}

	junk := filepath.Join(root, "junk.json")
	large := []byte(strings.Repeat("a", maxSettingsBytes+1))
	if err := os.WriteFile(junk, large, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(junk); err == nil {
		t.Fatal("超大坏文件应报错而不是回默认")
	}
}

func TestLoadDirectoryIsIOError(t *testing.T) {
	directory := t.TempDir()
	if _, err := Load(directory); err == nil {
		t.Fatal("读取目录应报 I/O 错误")
	}
}
