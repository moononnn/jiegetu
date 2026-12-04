; 安装器里只保留一件必要的事：卸载时清掉开机自启的注册表项。
;
; 曾经想在安装流程里加一页问「桌面图标 / 开机自启」，但 electron-builder 这个版本的模板
; 先定页面、后加载自定义脚本，customPageAfterChangeDir 钩子插不进去（编译时会报页面函数
; 没被引用）。那两问改成了装完启动时的引导窗口，见 main/welcome.cjs。
;
; 开机自启平时由程序自己用 app.setLoginItemSettings 管，安装器不写；这里只管卸载清理，
; 免得留一条指向已经删掉的程序的 Run 项。

!macro customUnInstall
  ; Electron 的 setLoginItemSettings 在 Windows 上写的是 HKCU 下的 Run 项，
  ; 值名形如 electron.app.<应用名>；旧版或者手工写过的可能就直接是应用名，两种都清。
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "${SHORTCUT_NAME}"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "electron.app.${SHORTCUT_NAME}"
!macroend
