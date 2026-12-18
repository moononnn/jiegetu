package settings

// 对外暴露的热键规范化入口：设置页发来的候选键要走同一套规则，
// 免得主进程与界面各认一套写法。实现与旧版 settings.cjs 一致。

// NormalizeHotkey 规范化截图热键；认不得返回 false。
func NormalizeHotkey(value string) (string, bool) { return normalizeHotkey(value) }

// NormalizeClipboardHotkey 规范化剪贴板历史热键：必须带修饰键。
func NormalizeClipboardHotkey(value string) (string, bool) { return normalizeClipboardHotkey(value) }

// NormalizeWallHotkey 规范化便签墙呼出键：允许单个修饰键。
func NormalizeWallHotkey(value string) (string, bool) { return normalizeWallHotkey(value) }
