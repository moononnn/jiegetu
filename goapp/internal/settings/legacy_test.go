package settings

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func baselineDefaults() Settings {
	return Settings{
		Hotkey: "F1",
		Theme:  "system",
		Clipboard: Clipboard{
			Hotkey:          "Ctrl+Alt+V",
			WallHotkey:      "Ctrl",
			PauseFullscreen: true,
			RetentionDays:   30,
			MaxHistoryItems: 1000,
			MaxStorageBytes: 2 * 1024 * 1024 * 1024,
			ExcludedApps:    []string{},
			StashEnabled:    true,
		},
	}
}

func TestDefaults(t *testing.T) {
	got := Defaults()
	want := baselineDefaults()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Defaults() = %+v, want %+v", got, want)
	}
	first := Defaults()
	first.Clipboard.ExcludedApps = append(first.Clipboard.ExcludedApps, "Chrome.exe")
	second := Defaults()
	if len(second.Clipboard.ExcludedApps) != 0 {
		t.Fatalf("默认排除名单被上一次调用污染：%+v", second.Clipboard.ExcludedApps)
	}
	if got.Clipboard.ExcludedApps == nil || second.Clipboard.ExcludedApps == nil {
		t.Fatal("默认排除名单必须是非 nil 空切片")
	}
}

func TestStashEnabledDefaultsOnAndKeepsExplicitOff(t *testing.T) {
	if !Defaults().Clipboard.StashEnabled {
		t.Fatal("一摞默认应开启")
	}
	on := DecodeLegacy([]byte(`{"clipboard":{"enabled":true}}`))
	if !on.Clipboard.StashEnabled {
		t.Fatalf("缺 stashEnabled 字段应按默认开：%+v", on.Clipboard)
	}
	off := DecodeLegacy([]byte(`{"clipboard":{"stashEnabled":false}}`))
	if off.Clipboard.StashEnabled {
		t.Fatalf("显式关掉应保留：%+v", off.Clipboard)
	}
	bad := DecodeLegacy([]byte(`{"clipboard":{"stashEnabled":"no"}}`))
	if !bad.Clipboard.StashEnabled {
		t.Fatalf("类型错应回默认开：%+v", bad.Clipboard)
	}
}

func TestNormalizeHotkey(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{"单功能键", "F1", "F1", true},
		{"小写不猜", "f9", "", false},
		{"F24", "F24", "F24", true},
		{"带修饰键也不能小写", "Ctrl+Shift+a", "", false},
		{"修饰键顺序固定", "Shift+Ctrl+A", "Ctrl+Shift+A", true},
		{"Electron 别名", "CommandOrControl+Alt+S", "Ctrl+Alt+S", true},
		{"Control 别名", "Control+A", "Ctrl+A", true},
		{"重复修饰键", "Ctrl+Ctrl+A", "", false},
		{"单字母抢打字", "A", "", false},
		{"尾部加号", "Ctrl+", "", false},
		{"空串", "", "", false},
		{"Ctrl+F1", "Ctrl+F1", "Ctrl+F1", true},
		{"Alt+PageDown", "Alt+PageDown", "Alt+PageDown", true},
		{"F25", "F25", "", false},
		{"空白折叠", " Ctrl + Alt + V ", "Ctrl+Alt+V", true},
		{"Super+Tab", "Super+Tab", "Super+Tab", true},
		{"修饰键当主键", "Ctrl+Alt+Super", "", false},
		{"超长", strings.Repeat("Ctrl+", 9) + "A", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := normalizeHotkey(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("normalizeHotkey(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestClipboardAndWallHotkeysAreDifferent(t *testing.T) {
	clipboardCases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"Ctrl+Alt+V", "Ctrl+Alt+V", true},
		{"Shift+Alt+V", "Alt+Shift+V", true},
		{"Ctrl+F1", "Ctrl+F1", true},
		{"F1", "", false},
		{"A", "", false},
		{"Ctrl", "", false},
		{"Ctrl+", "", false},
		{"", "", false},
	}
	for _, tc := range clipboardCases {
		got, ok := normalizeClipboardHotkey(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("normalizeClipboardHotkey(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	wallCases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"Ctrl", "Ctrl", true},
		{"Alt", "Alt", true},
		{"Shift+Ctrl", "Ctrl+Shift", true},
		{"Ctrl+Alt", "Ctrl+Alt", true},
		{"Ctrl+Ctrl", "", false},
		{"Ctrl+", "", false},
		{"", "", false},
		{"A", "", false},
		{"F1", "F1", true},
		{"Ctrl+A", "Ctrl+A", true},
	}
	for _, tc := range wallCases {
		got, ok := normalizeWallHotkey(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("normalizeWallHotkey(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDecodeLegacyBadInputs(t *testing.T) {
	bad := []string{
		"",
		"{这不是 JSON",
		"not json",
		"null",
		"[]",
		`"x"`,
		"5",
		"true",
		"{}",
	}
	want := baselineDefaults()
	for _, data := range bad {
		if got := DecodeLegacy([]byte(data)); !reflect.DeepEqual(got, want) {
			t.Fatalf("DecodeLegacy(%q) = %+v, want defaults %+v", data, got, want)
		}
	}
}

func TestDecodeLegacyMissingFieldsKeepClipboardOff(t *testing.T) {
	defaults := baselineDefaults()
	inputs := []string{
		`{"hotkey":"Ctrl+Alt+8"}`,
		`{"autoLaunch":true}`,
		`{"clipboard":null}`,
		`{"clipboard":{}}`,
		`{"clipboard":"x"}`,
	}
	for _, data := range inputs {
		got := DecodeLegacy([]byte(data))
		if !reflect.DeepEqual(got.Clipboard, defaults.Clipboard) {
			t.Fatalf("DecodeLegacy(%q).Clipboard = %+v, want defaults %+v", data, got.Clipboard, defaults.Clipboard)
		}
		if got.Clipboard.Enabled {
			t.Fatalf("DecodeLegacy(%q) 缺字段却打开了剪贴板历史", data)
		}
		if got.Clipboard.ExcludedApps == nil {
			t.Fatalf("DecodeLegacy(%q) 排除名单必须是空切片而不是 nil", data)
		}
	}
	got := DecodeLegacy([]byte(`{"hotkey":"Ctrl+Alt+8"}`))
	if got.Hotkey != "Ctrl+Alt+8" {
		t.Fatalf("其它字段没有照旧读出：%+v", got)
	}
}

const legacyFullJSON = `{"hotkey":"Shift+Ctrl+K","autoLaunch":true,"saveFolder":"C:\\截图\\图片","lastSaveFolder":"D:/另存/位置","theme":"dark","roundedOutput":true,"clipboard":{"enabled":true,"paused":true,"hotkey":"Shift+Alt+V","wallHotkey":"Shift+Ctrl","pauseFullscreen":false,"retentionDays":7,"maxHistoryItems":200,"maxStorageBytes":1073741824,"excludedApps":["Chrome.exe","chrome.exe"," WeChat ","",5,"钉钉"]}}`

func TestDecodeLegacyValidFull(t *testing.T) {
	want := Settings{
		Hotkey:         "Ctrl+Shift+K",
		AutoLaunch:     true,
		SaveFolder:     "C:\\截图\\图片",
		LastSaveFolder: "D:/另存/位置",
		Theme:          "dark",
		RoundedOutput:  true,
		Clipboard: Clipboard{
			Enabled:         true,
			Paused:          true,
			Hotkey:          "Alt+Shift+V",
			WallHotkey:      "Ctrl+Shift",
			PauseFullscreen: false,
			RetentionDays:   7,
			MaxHistoryItems: 200,
			MaxStorageBytes: 1 << 30,
			ExcludedApps:    []string{"Chrome.exe", "WeChat", "钉钉"},
			StashEnabled:    true,
		},
	}
	if got := DecodeLegacy([]byte(legacyFullJSON)); !reflect.DeepEqual(got, want) {
		t.Fatalf("DecodeLegacy(full) = %+v, want %+v", got, want)
	}
}

const legacyBaseJSON = `{"hotkey":"Ctrl+Alt+8","autoLaunch":true,"saveFolder":"C:\\shots","lastSaveFolder":"D:\\picked","theme":"dark","roundedOutput":true,"clipboard":{"enabled":true,"paused":true,"hotkey":"Ctrl+Alt+V","wallHotkey":"Ctrl+Shift","pauseFullscreen":false,"retentionDays":90,"maxHistoryItems":500,"maxStorageBytes":1073741824,"excludedApps":["Chrome.exe"]}}`

func legacyBaseWant() Settings {
	return Settings{
		Hotkey:         "Ctrl+Alt+8",
		AutoLaunch:     true,
		SaveFolder:     "C:\\shots",
		LastSaveFolder: "D:\\picked",
		Theme:          "dark",
		RoundedOutput:  true,
		Clipboard: Clipboard{
			Enabled:         true,
			Paused:          true,
			Hotkey:          "Ctrl+Alt+V",
			WallHotkey:      "Ctrl+Shift",
			PauseFullscreen: false,
			RetentionDays:   90,
			MaxHistoryItems: 500,
			MaxStorageBytes: 1 << 30,
			ExcludedApps:    []string{"Chrome.exe"},
			StashEnabled:    true,
		},
	}
}

func encodeWithMutation(t *testing.T, raw string, mutate func(map[string]any)) []byte {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		t.Fatalf("fixture 不是 JSON：%v", err)
	}
	mutate(object)
	data, err := json.Marshal(object)
	if err != nil {
		t.Fatalf("fixture 重编码失败：%v", err)
	}
	return data
}

func TestDecodeLegacyIllegalSingleFieldKeepsOthers(t *testing.T) {
	base := legacyBaseWant()
	clipboardOf := func(object map[string]any) map[string]any {
		clipboard, ok := object["clipboard"].(map[string]any)
		if !ok {
			t.Fatal("fixture 缺 clipboard 对象")
		}
		return clipboard
	}
	cases := []struct {
		name   string
		mutate func(map[string]any)
		want   func(*Settings)
	}{
		{"hotkey 非法字符串", func(o map[string]any) { o["hotkey"] = "A" }, func(s *Settings) { s.Hotkey = "F1" }},
		{"hotkey 类型错", func(o map[string]any) { o["hotkey"] = 1 }, func(s *Settings) { s.Hotkey = "F1" }},
		{"autoLaunch 字符串", func(o map[string]any) { o["autoLaunch"] = "yes" }, func(s *Settings) { s.AutoLaunch = false }},
		{"autoLaunch 数字", func(o map[string]any) { o["autoLaunch"] = 1 }, func(s *Settings) { s.AutoLaunch = false }},
		{"saveFolder 相对路径", func(o map[string]any) { o["saveFolder"] = "relative/path" }, func(s *Settings) { s.SaveFolder = "" }},
		{"saveFolder 类型错", func(o map[string]any) { o["saveFolder"] = 42 }, func(s *Settings) { s.SaveFolder = "" }},
		{"lastSaveFolder 盘符相对路径", func(o map[string]any) { o["lastSaveFolder"] = "C:foo" }, func(s *Settings) { s.LastSaveFolder = "" }},
		{"theme 认不得", func(o map[string]any) { o["theme"] = "neon" }, func(s *Settings) { s.Theme = "system" }},
		{"theme 类型错", func(o map[string]any) { o["theme"] = 1 }, func(s *Settings) { s.Theme = "system" }},
		{"theme 数组", func(o map[string]any) { o["theme"] = []any{"dark"} }, func(s *Settings) { s.Theme = "system" }},
		{"roundedOutput 字符串", func(o map[string]any) { o["roundedOutput"] = "true" }, func(s *Settings) { s.RoundedOutput = false }},
		{"clipboard.enabled 字符串", func(o map[string]any) { clipboardOf(o)["enabled"] = "yes" }, func(s *Settings) { s.Clipboard.Enabled = false }},
		{"clipboard.enabled 数字", func(o map[string]any) { clipboardOf(o)["enabled"] = 1 }, func(s *Settings) { s.Clipboard.Enabled = false }},
		{"clipboard.paused 字符串", func(o map[string]any) { clipboardOf(o)["paused"] = "yes" }, func(s *Settings) { s.Clipboard.Paused = false }},
		{"剪贴板热键单功能键", func(o map[string]any) { clipboardOf(o)["hotkey"] = "F1" }, func(s *Settings) { s.Clipboard.Hotkey = "Ctrl+Alt+V" }},
		{"剪贴板热键只有修饰键", func(o map[string]any) { clipboardOf(o)["hotkey"] = "Ctrl" }, func(s *Settings) { s.Clipboard.Hotkey = "Ctrl+Alt+V" }},
		{"剪贴板热键类型错", func(o map[string]any) { clipboardOf(o)["hotkey"] = 5 }, func(s *Settings) { s.Clipboard.Hotkey = "Ctrl+Alt+V" }},
		{"便签墙热键单字母", func(o map[string]any) { clipboardOf(o)["wallHotkey"] = "A" }, func(s *Settings) { s.Clipboard.WallHotkey = "Ctrl" }},
		{"便签墙热键重复修饰键", func(o map[string]any) { clipboardOf(o)["wallHotkey"] = "Ctrl+Ctrl" }, func(s *Settings) { s.Clipboard.WallHotkey = "Ctrl" }},
		{"全屏暂停类型错", func(o map[string]any) { clipboardOf(o)["pauseFullscreen"] = "x" }, func(s *Settings) { s.Clipboard.PauseFullscreen = true }},
		{"保留天数不在档位", func(o map[string]any) { clipboardOf(o)["retentionDays"] = 3 }, func(s *Settings) { s.Clipboard.RetentionDays = 30 }},
		{"保留天数是字符串", func(o map[string]any) { clipboardOf(o)["retentionDays"] = "90" }, func(s *Settings) { s.Clipboard.RetentionDays = 30 }},
		{"条数上限非法", func(o map[string]any) { clipboardOf(o)["maxHistoryItems"] = 999 }, func(s *Settings) { s.Clipboard.MaxHistoryItems = 1000 }},
		{"磁盘上限不在档位", func(o map[string]any) { clipboardOf(o)["maxStorageBytes"] = 3 << 30 }, func(s *Settings) { s.Clipboard.MaxStorageBytes = 2 << 30 }},
		{"排除名单不是数组", func(o map[string]any) { clipboardOf(o)["excludedApps"] = "chrome" }, func(s *Settings) { s.Clipboard.ExcludedApps = []string{} }},
		{"排除名单是数字", func(o map[string]any) { clipboardOf(o)["excludedApps"] = 5 }, func(s *Settings) { s.Clipboard.ExcludedApps = []string{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := base
			tc.want(&want)
			got := DecodeLegacy(encodeWithMutation(t, legacyBaseJSON, tc.mutate))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("单字段非法时丢了其它字段：got %+v, want %+v", got, want)
			}
		})
	}
}

func TestDecodeLegacyChoiceTiers(t *testing.T) {
	validDays := []int{7, 30, 90, 365}
	for _, days := range validDays {
		got := DecodeLegacy(encodeWithMutation(t, legacyBaseJSON, func(o map[string]any) {
			o["clipboard"].(map[string]any)["retentionDays"] = float64(days)
		}))
		if got.Clipboard.RetentionDays != days {
			t.Fatalf("retentionDays %d 应原样接受，得到 %d", days, got.Clipboard.RetentionDays)
		}
	}
	validItems := []int{200, 500, 1000, 2000}
	for _, items := range validItems {
		got := DecodeLegacy(encodeWithMutation(t, legacyBaseJSON, func(o map[string]any) {
			o["clipboard"].(map[string]any)["maxHistoryItems"] = float64(items)
		}))
		if got.Clipboard.MaxHistoryItems != items {
			t.Fatalf("maxHistoryItems %d 应原样接受，得到 %d", items, got.Clipboard.MaxHistoryItems)
		}
	}
	validStorage := []int64{1 << 30, 2 << 30, 5 << 30}
	for _, size := range validStorage {
		got := DecodeLegacy(encodeWithMutation(t, legacyBaseJSON, func(o map[string]any) {
			o["clipboard"].(map[string]any)["maxStorageBytes"] = float64(size)
		}))
		if got.Clipboard.MaxStorageBytes != size {
			t.Fatalf("maxStorageBytes %d 应原样接受，得到 %d", size, got.Clipboard.MaxStorageBytes)
		}
	}
	badNumbers := []float64{3, -1, 30.5, 0}
	for _, value := range badNumbers {
		got := DecodeLegacy(encodeWithMutation(t, legacyBaseJSON, func(o map[string]any) {
			o["clipboard"].(map[string]any)["retentionDays"] = value
		}))
		if got.Clipboard.RetentionDays != 30 {
			t.Fatalf("retentionDays %v 应回默认 30，得到 %d", value, got.Clipboard.RetentionDays)
		}
	}
	got := DecodeLegacy(encodeWithMutation(t, legacyBaseJSON, func(o map[string]any) {
		o["clipboard"].(map[string]any)["retentionDays"] = nil
	}))
	if got.Clipboard.RetentionDays != 30 {
		t.Fatalf("retentionDays null 应回默认 30，得到 %d", got.Clipboard.RetentionDays)
	}
}

func TestDecodeLegacyExcludedAppsRules(t *testing.T) {
	longName := strings.Repeat("字", 121)
	got := DecodeLegacy([]byte(`{"clipboard":{"excludedApps":[" Chrome.exe ","chrome.EXE","WeChat","","  ",7,"` + longName + `","钉钉"]}}`))
	want := []string{"Chrome.exe", "WeChat", "钉钉"}
	if !reflect.DeepEqual(got.Clipboard.ExcludedApps, want) {
		t.Fatalf("排除名单清洗结果 = %#v, want %#v", got.Clipboard.ExcludedApps, want)
	}

	boundary := strings.Repeat("字", 120)
	got = DecodeLegacy([]byte(`{"clipboard":{"excludedApps":["` + boundary + `"]}}`))
	if !reflect.DeepEqual(got.Clipboard.ExcludedApps, []string{boundary}) {
		t.Fatalf("120 字名称应保留，得到 %#v", got.Clipboard.ExcludedApps)
	}

	var list []any
	for i := 0; i < 55; i++ {
		list = append(list, "App"+strings.Repeat("0", 3-len(itoa(i)))+itoa(i))
	}
	data, err := json.Marshal(map[string]any{"clipboard": map[string]any{"excludedApps": list}})
	if err != nil {
		t.Fatal(err)
	}
	got = DecodeLegacy(data)
	if len(got.Clipboard.ExcludedApps) != 50 {
		t.Fatalf("排除名单最多 50 条，得到 %d 条", len(got.Clipboard.ExcludedApps))
	}
	if got.Clipboard.ExcludedApps[0] != "App000" || got.Clipboard.ExcludedApps[49] != "App049" {
		t.Fatalf("截断顺序不对：%#v", got.Clipboard.ExcludedApps[:3])
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

func TestAbsoluteDirectory(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{`C:\JieGeShots`, `C:\JieGeShots`, true},
		{`C:\截图\图片`, `C:\截图\图片`, true},
		{`C:/截图/图片`, `C:/截图/图片`, true},
		{`\\server\share\图`, `\\server\share\图`, true},
		{`\foo`, `\foo`, true},
		{`/tmp/x`, `/tmp/x`, true},
		{` C:\shots `, `C:\shots`, true},
		{`C:\`, `C:\`, true},
		{`relative/path`, "", false},
		{`C:foo`, "", false},
		{`C:`, "", false},
		{``, "", false},
		{"C:\\a\x00b", "", false},
	}
	for _, tc := range cases {
		got, ok := absoluteDirectory(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("absoluteDirectory(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	longOK := `C:\` + strings.Repeat("a", 397)
	if got, ok := absoluteDirectory(longOK); !ok || got != longOK {
		t.Fatalf("400 字绝对路径应接受，得到 (%q, %v)", got, ok)
	}
	longTooMuch := `C:\` + strings.Repeat("a", 398)
	if _, ok := absoluteDirectory(longTooMuch); ok {
		t.Fatalf("401 字路径应拒绝")
	}
	got := DecodeLegacy([]byte(`{"saveFolder":"C:\\截图\\图片","lastSaveFolder":"relative/path"}`))
	if got.SaveFolder != `C:\截图\图片` || got.LastSaveFolder != "" {
		t.Fatalf("中文绝对路径未原样保留或相对路径未回默认：%+v", got)
	}
}

func TestDecodeLegacyNoSliceAliasAcrossSources(t *testing.T) {
	firstData := []byte(`{"clipboard":{"excludedApps":["Chrome.exe"]}}`)
	secondData := []byte(`{"clipboard":{"excludedApps":["WeChat"]}}`)
	first := DecodeLegacy(firstData)
	second := DecodeLegacy(secondData)
	first.Clipboard.ExcludedApps[0] = "Mutated"
	if second.Clipboard.ExcludedApps[0] != "WeChat" {
		t.Fatalf("两次解码的排除名单互相 alias：%+v", second.Clipboard.ExcludedApps)
	}
	if again := DecodeLegacy(firstData); again.Clipboard.ExcludedApps[0] != "Chrome.exe" {
		t.Fatalf("同数据再解码被前一次改动污染：%+v", again.Clipboard.ExcludedApps)
	}
	defaults := Defaults()
	defaults.Clipboard.ExcludedApps = append(defaults.Clipboard.ExcludedApps, "Polluted")
	fresh := DecodeLegacy([]byte(`{}`))
	if len(fresh.Clipboard.ExcludedApps) != 0 {
		t.Fatalf("Defaults 的切片污染了解码结果：%+v", fresh.Clipboard.ExcludedApps)
	}
	if len(Defaults().Clipboard.ExcludedApps) != 0 {
		t.Fatal("包级默认值被污染")
	}
}

func TestLegacyNumericOverflowAndUTF16Limits(t *testing.T) {
	s := DecodeLegacy([]byte(`{"theme":"dark","clipboard":{"enabled":true,"retentionDays":1e999}}`))
	if s.Theme != "dark" || !s.Clipboard.Enabled || s.Clipboard.RetentionDays != 30 {
		t.Fatalf("有效字段被坏数字影响：%+v", s)
	}
	tooLongApp := strings.Repeat("🌱", 61)
	apps := normalizeApps([]any{tooLongApp, strings.Repeat("🌱", 60)})
	if len(apps) != 1 || legacyStringLength(apps[0]) != 120 {
		t.Fatalf("没有按 UTF-16 校验边界：%v", apps)
	}
	if key, ok := normalizeHotkey("\ufeffControl+ A\u00a0"); !ok || key != "Ctrl+A" {
		t.Fatalf("旧版空白规则不匹配：%q", key)
	}
}

func TestDecodeLegacyIgnoresUnknownAndDuplicateKeys(t *testing.T) {
	got := DecodeLegacy([]byte(`{"unknown":1,"clipboard":{"nope":true},"theme":"dark","theme":"light"}`))
	if got.Theme != "light" {
		t.Fatalf("重复键应后者覆盖，得到 theme=%q", got.Theme)
	}
	if !reflect.DeepEqual(got.Clipboard, baselineDefaults().Clipboard) {
		t.Fatalf("未知嵌套字段影响了默认剪贴板：%+v", got.Clipboard)
	}
}
