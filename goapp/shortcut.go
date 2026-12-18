package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

// 安装版的桌面快捷方式名。
// 走 Windows 自带的 PowerShell + WScript.Shell，不额外引依赖。
const desktopShortcutName = "截个图"

// runPowerShell 用 EncodedCommand 传脚本：路径里有中文也不会乱码。
func runPowerShell(script string) (string, error) {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, len(units)*2)
	for i, unit := range units {
		buf[i*2] = byte(unit)
		buf[i*2+1] = byte(unit >> 8)
	}
	encoded := base64.StdEncoding.EncodeToString(buf)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// psQuote 把值包成 PowerShell 单引号字符串，内部的引号翻倍。
func psQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// desktopShortcutExists reports only a shortcut pointing to this executable.
func desktopShortcutExists() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	script := `$p = Join-Path ([Environment]::GetFolderPath('Desktop')) ` +
		psQuote(desktopShortcutName+".lnk") + `
if (Test-Path -LiteralPath $p -PathType Leaf) {
    $s = (New-Object -ComObject WScript.Shell).CreateShortcut($p)
    if ($s.TargetPath -ieq ` + psQuote(exe) + `) { 'yes' }
}`
	out, err := runPowerShell(script)
	return err == nil && out == "yes"
}

// setDesktopShortcut 按开关建桌面快捷方式。
// 只建不删：试用期不动她桌面上已有的东西，取消勾选只表示「这次不新建」。
func setDesktopShortcut(on bool) error {
	if !on {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	lnkExpr := `Join-Path ([Environment]::GetFolderPath('Desktop')) ` + psQuote(desktopShortcutName+".lnk")
	script := `$lnk = ` + lnkExpr + `
$s = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk)
$target = ` + psQuote(exe) + `
if ((Test-Path -LiteralPath $lnk) -and $s.TargetPath -ine $target) { exit 2 }
$s.TargetPath = $target
$s.WorkingDirectory = ` + psQuote(filepath.Dir(exe)) + `
$s.IconLocation = ` + psQuote(exe+",0") + `
$s.Description = '截个图'
$s.Save()`
	_, err = runPowerShell(script)
	return err
}
