// Package settings 提供截个图设置的只读兼容模型。
package settings

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// Settings 对应旧版 0.97.0 设置 JSON 的顶层结构，json tag 保留原键名。
type Settings struct {
	Hotkey         string    `json:"hotkey"`
	AutoLaunch     bool      `json:"autoLaunch"`
	SaveFolder     string    `json:"saveFolder"`
	LastSaveFolder string    `json:"lastSaveFolder"`
	Theme          string    `json:"theme"`
	RoundedOutput  bool      `json:"roundedOutput"`
	Clipboard      Clipboard `json:"clipboard"`
	// 只在安装版明确开过自启时为真；迁入的旧偏好不能代替授权。
	InstalledLaunch bool `json:"goInstalledLaunch,omitempty"`
}

// Clipboard 对应旧版设置里的剪贴板子对象，缺字段一律回默认且绝不自动开启记录。
type Clipboard struct {
	Enabled         bool     `json:"enabled"`
	Paused          bool     `json:"paused"`
	Hotkey          string   `json:"hotkey"`
	WallHotkey      string   `json:"wallHotkey"`
	PauseFullscreen bool     `json:"pauseFullscreen"`
	RetentionDays   int      `json:"retentionDays"`
	MaxHistoryItems int      `json:"maxHistoryItems"`
	MaxStorageBytes int64    `json:"maxStorageBytes"`
	ExcludedApps    []string `json:"excludedApps"`
	// StashEnabled 是「一摞」总开关；默认开，旧设置缺字段也按开。
	StashEnabled bool `json:"stashEnabled"`
	// HistoryDir 是用户给剪贴板历史另选的存放目录；空表示默认目录。
	HistoryDir string `json:"historyDir,omitempty"`
}

const (
	defaultHotkey          = "F1"
	defaultTheme           = "system"
	defaultClipboardHotkey = "Ctrl+Alt+V"
	defaultWallHotkey      = "Ctrl"
	defaultRetentionDays   = 30
	defaultMaxHistoryItems = 1000
	defaultMaxStorageBytes = int64(2 * 1024 * 1024 * 1024)
)

var (
	themeSources         = []string{"system", "light", "dark"}
	retentionDayChoices  = []int{7, 30, 90, 365}
	maxHistoryChoices    = []int{200, 500, 1000, 2000}
	maxStorageChoices    = []int64{1 << 30, 2 << 30, 5 << 30}
	modifierOrder        = []string{"Ctrl", "Alt", "Shift", "Super"}
	hotkeyKeyPattern     = regexp.MustCompile(`^(?:F(?:[1-9]|1[0-9]|2[0-4])|[A-Z0-9]|Up|Down|Left|Right|Home|End|PageUp|PageDown|Space|Tab)$`)
	functionKeyPattern   = regexp.MustCompile(`^F(?:[1-9]|1[0-9]|2[0-4])$`)
	modifierPrefixRegexp = regexp.MustCompile(`^(?:(?:Ctrl|Alt|Shift|Super)\+)+`)
)

// Defaults 返回旧版设置的默认值。排除名单每次都是新切片，不与任何调用方共享。
func Defaults() Settings {
	return Settings{
		Hotkey: defaultHotkey,
		Theme:  defaultTheme,
		Clipboard: Clipboard{
			Hotkey:          defaultClipboardHotkey,
			WallHotkey:      defaultWallHotkey,
			PauseFullscreen: true,
			RetentionDays:   defaultRetentionDays,
			MaxHistoryItems: defaultMaxHistoryItems,
			MaxStorageBytes: defaultMaxStorageBytes,
			ExcludedApps:    []string{},
			StashEnabled:    true,
		},
	}
}

// DecodeLegacy 只解析调用方给出的 JSON：坏 JSON、缺字段、类型错都逐字段回默认。
// 它不读写磁盘、不碰系统自启、不注册热键或剪贴板。
func DecodeLegacy(data []byte) Settings {
	state := Defaults()
	if !json.Valid(data) {
		return state
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // 数字越界只影响自身字段，不能丢弃其它有效设置。
	var object map[string]any
	if err := dec.Decode(&object); err != nil || object == nil {
		return state
	}
	if value, ok := object["hotkey"]; ok {
		if text, ok := value.(string); ok {
			if hotkey, ok := normalizeHotkey(text); ok {
				state.Hotkey = hotkey
			}
		}
	}
	if value, ok := object["autoLaunch"].(bool); ok {
		state.AutoLaunch = value
	}
	state.InstalledLaunch = state.AutoLaunch && object["goInstalledLaunch"] == true
	if value, ok := object["saveFolder"]; ok {
		if text, ok := value.(string); ok {
			if folder, ok := absoluteDirectory(text); ok {
				state.SaveFolder = folder
			}
		}
	}
	if value, ok := object["lastSaveFolder"]; ok {
		if text, ok := value.(string); ok {
			if folder, ok := absoluteDirectory(text); ok {
				state.LastSaveFolder = folder
			}
		}
	}
	if value, ok := object["theme"]; ok {
		if text, ok := value.(string); ok && isThemeSource(text) {
			state.Theme = text
		}
	}
	if value, ok := object["roundedOutput"].(bool); ok && value {
		state.RoundedOutput = true
	}
	if value, ok := object["clipboard"]; ok {
		if rawClipboard, ok := value.(map[string]any); ok {
			state.Clipboard = normalizeClipboard(rawClipboard)
		}
	}
	return state
}

func normalizeClipboard(raw map[string]any) Clipboard {
	next := Defaults().Clipboard
	if value, ok := raw["enabled"].(bool); ok && value {
		next.Enabled = true
	}
	if value, ok := raw["paused"].(bool); ok && value {
		next.Paused = true
	}
	if value, ok := raw["hotkey"].(string); ok {
		if hotkey, ok := normalizeClipboardHotkey(value); ok {
			next.Hotkey = hotkey
		}
	}
	if value, ok := raw["wallHotkey"].(string); ok {
		if hotkey, ok := normalizeWallHotkey(value); ok {
			next.WallHotkey = hotkey
		}
	}
	if value, ok := raw["pauseFullscreen"].(bool); ok && !value {
		next.PauseFullscreen = false
	}
	if value, ok := raw["retentionDays"]; ok {
		if days, ok := choiceInt(value, retentionDayChoices); ok {
			next.RetentionDays = days
		}
	}
	if value, ok := raw["maxHistoryItems"]; ok {
		if items, ok := choiceInt(value, maxHistoryChoices); ok {
			next.MaxHistoryItems = items
		}
	}
	if value, ok := raw["maxStorageBytes"]; ok {
		if size, ok := choiceInt64(value, maxStorageChoices); ok {
			next.MaxStorageBytes = size
		}
	}
	if value, ok := raw["excludedApps"].([]any); ok {
		next.ExcludedApps = normalizeApps(value)
	}
	if value, ok := raw["stashEnabled"].(bool); ok && !value {
		next.StashEnabled = false
	}
	if value, ok := raw["historyDir"].(string); ok {
		if dir, ok := absoluteDirectory(value); ok {
			next.HistoryDir = dir
		}
	}
	return next
}

func normalizeApps(value []any) []string {
	out := []string{}
	seen := make(map[string]struct{}, len(value))
	for _, item := range value {
		text, ok := item.(string)
		if !ok {
			continue
		}
		name := strings.TrimFunc(text, legacyWhitespace)
		if name == "" || legacyStringLength(name) > 120 {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
		if len(out) >= 50 {
			break
		}
	}
	return out
}

func normalizeHotkey(value string) (string, bool) {
	text := stripWhitespace(value)
	if text == "" || legacyStringLength(text) > 40 {
		return "", false
	}
	parts := strings.Split(text, "+")
	for i, part := range parts {
		if part == "CommandOrControl" || part == "Control" {
			parts[i] = "Ctrl"
		}
	}
	key := parts[len(parts)-1]
	if key == "" || !hotkeyKeyPattern.MatchString(key) {
		return "", false
	}
	modifiers := make(map[string]struct{}, len(parts)-1)
	for _, part := range parts[:len(parts)-1] {
		if !isModifier(part) {
			return "", false
		}
		if _, exists := modifiers[part]; exists {
			return "", false
		}
		modifiers[part] = struct{}{}
	}
	if len(modifiers) == 0 && !functionKeyPattern.MatchString(key) {
		return "", false
	}
	normalized := make([]string, 0, len(modifiers)+1)
	for _, name := range modifierOrder {
		if _, exists := modifiers[name]; exists {
			normalized = append(normalized, name)
		}
	}
	normalized = append(normalized, key)
	return strings.Join(normalized, "+"), true
}

// normalizeClipboardHotkey 要求至少一个修饰键，单功能键留给截图热键。
func normalizeClipboardHotkey(value string) (string, bool) {
	hotkey, ok := normalizeHotkey(value)
	if !ok || !modifierPrefixRegexp.MatchString(hotkey) {
		return "", false
	}
	return hotkey, true
}

// normalizeWallHotkey 允许光一个修饰键（按住再拖鼠标），也接受普通组合键。
func normalizeWallHotkey(value string) (string, bool) {
	text := stripWhitespace(value)
	if text == "" || legacyStringLength(text) > 40 {
		return "", false
	}
	parts := strings.Split(text, "+")
	allModifiers := true
	seen := make(map[string]struct{}, len(parts))
	for i, part := range parts {
		if part == "CommandOrControl" || part == "Control" {
			part = "Ctrl"
			parts[i] = part
		}
		if !isModifier(part) {
			allModifiers = false
			break
		}
		if _, exists := seen[part]; exists {
			return "", false
		}
		seen[part] = struct{}{}
	}
	if allModifiers {
		normalized := make([]string, 0, len(parts))
		for _, name := range modifierOrder {
			if _, exists := seen[name]; exists {
				normalized = append(normalized, name)
			}
		}
		return strings.Join(normalized, "+"), true
	}
	return normalizeHotkey(text)
}

func absoluteDirectory(value string) (string, bool) {
	text := strings.TrimFunc(value, legacyWhitespace)
	length := legacyStringLength(text)
	if length < 3 || length > 400 || strings.ContainsRune(text, 0) {
		return "", false
	}
	if !windowsAbsolute(text) {
		return "", false
	}
	return text, true
}

// windowsAbsolute 按 Node path.win32.isAbsolute 的判定：盘符加绝对分隔符、
// 前导斜杠或反斜杠（含 UNC）算绝对路径，盘符相对路径（C:foo）不算。
func windowsAbsolute(text string) bool {
	runes := []rune(text)
	if len(runes) == 0 {
		return false
	}
	if runes[0] == '/' || runes[0] == '\\' {
		return true
	}
	if len(runes) >= 3 && isASCIILetter(runes[0]) && runes[1] == ':' &&
		(runes[2] == '\\' || runes[2] == '/') {
		return true
	}
	return false
}

func isASCIILetter(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

func isModifier(value string) bool {
	for _, name := range modifierOrder {
		if value == name {
			return true
		}
	}
	return false
}

func isThemeSource(value string) bool {
	for _, source := range themeSources {
		if value == source {
			return true
		}
	}
	return false
}

func stripWhitespace(value string) string {
	return strings.Join(strings.FieldsFunc(value, legacyWhitespace), "")
}

func legacyWhitespace(r rune) bool { return r == '\ufeff' || (r != '\u0085' && unicode.IsSpace(r)) }

// JavaScript String.length counts UTF-16 units, including two for supplementary characters.
func legacyStringLength(value string) int {
	n := 0
	for _, r := range value {
		n++
		if r > '\uffff' {
			n++
		}
	}
	return n
}

func choiceInt(value any, choices []int) (int, bool) {
	number, ok := jsonNumber(value)
	if !ok {
		return 0, false
	}
	for _, choice := range choices {
		if number == float64(choice) {
			return choice, true
		}
	}
	return 0, false
}

func choiceInt64(value any, choices []int64) (int64, bool) {
	number, ok := jsonNumber(value)
	if !ok {
		return 0, false
	}
	for _, choice := range choices {
		if number == float64(choice) {
			return choice, true
		}
	}
	return 0, false
}

func jsonNumber(value any) (float64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := number.Float64()
	return parsed, err == nil
}
