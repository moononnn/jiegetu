; 安装器里两件事：装完留一个“下次启动先问一次”的标记；卸载时清快捷方式、自启项和引导记号，
; 卸载向导里再给一个“要不要连数据一起删”的勾选框（默认不勾）。
;
; 曾经想在安装流程里加一页问「桌面图标 / 开机自启」，但 electron-builder 这个版本的模板
; 先定页面、后加载自定义脚本，customPageAfterChangeDir 钩子插不进去（编译时会报页面函数
; 没被引用）。那两问改成了装完启动时的引导窗口，见 main/welcome.cjs。
;
; 开机自启平时由程序自己用 app.setLoginItemSettings 管，安装器不写；这里只管卸载清理，
; 免得留一条指向已经删掉的程序的 Run 项。

; 每次装完（含覆盖升级）留一个待问标记：程序下次启动会先问一遍桌面图标和开机自启，
; 问完自己把标记删掉。目录必须与主进程写死的 userData 一致（main/index.cjs 第 90 行）。
!macro customInstall
  CreateDirectory "$APPDATA\截个长 · 捕获验证"
  ClearErrors
  FileOpen $0 "$APPDATA\截个长 · 捕获验证\welcome-pending" w
  IfErrors welcome_pending_done
  FileWrite $0 "installed"
  FileClose $0
  welcome_pending_done:
!macroend

; 卸载向导的“要不要连数据一起删”页。
; 位置：用 customUnWelcomePage 插在卸载欢迎页后面——用户一进来就先选，而不是卸到一半才问。
; 注意：宏的展开点在 assistedInstaller.nsh 的页面序列里，比本文件被 include 的位置晚；
; 本文件被 include 时 MUI_HEADER_TEXT 这些宏还没定义，所以 include 与 Function 都写在宏里，
; 等展开时才解析——否则一打包就报 “error in script”。
!macro customUnWelcomePage
  !insertmacro MUI_UNPAGE_WELCOME
  !include nsDialogs.nsh
  !include WinMessages.nsh
  Var UnDeleteDataCheckbox
  Var UnDeleteDataState
  Function un.jgcDataPage
    !insertmacro MUI_HEADER_TEXT "要连截个图存的数据一起删吗？" "不勾就保留：剪贴板历史、便签墙内容、设置和日志都留着，下次装回来还能接着用。"
    nsDialogs::Create 1018
    Pop $0
    ${If} $0 == error
      Abort
    ${EndIf}
    ${NSD_CreateCheckbox} 0 10u 100% 12u "连这些数据一起删掉（剪贴板历史、便签墙、设置、日志）"
    Pop $UnDeleteDataCheckbox
    ${NSD_CreateLabel} 0 38u 100% 70u "你磁盘上原来的图片和文件不会被删——剪贴板里存的一直是副本，不是原件。$\r$\n$\r$\n不勾选就什么都不动，只是把程序本体卸掉。"
    Pop $0
    nsDialogs::Show
  FunctionEnd
  ; 这一页只记下勾选状态，真正删数据留到 customUnInstall 里做。
  ; 页面离场后用户还能在后面的进度页点「取消」：若在这里就 RMDir，人一取消，
  ; 程序还在、数据已经没了，是最不该出现的组合。
  Function un.jgcDataPageLeave
    ${NSD_GetState} $UnDeleteDataCheckbox $UnDeleteDataState
  FunctionEnd
  UninstPage custom un.jgcDataPage un.jgcDataPageLeave
!macroend

!macro customUnInstall
  ; 桌面快捷方式是引导窗口用 shell.writeShortcutLink 建的，安装器不认识它。
  ; 她的桌面重定向到了 K 盘；$DESKTOP 在个别卸载环境会回给系统默认那个空目录，
  ; 所以先读注册表拿真实桌面路径，再用 $DESKTOP 兜一次，两条都删。
  ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders" "Desktop"
  StrCmp $0 "" shortcut_done
  ExpandEnvStrings $0 "$0"
  Delete "$0\${SHORTCUT_NAME}.lnk"
  shortcut_done:
  Delete "$DESKTOP\${SHORTCUT_NAME}.lnk"
  ; 卸载就是重新开始：把“引导问过了”的记号一起清掉，重装后才会再问一次桌面图标与开机自启。
  Delete "$APPDATA\截个长 · 捕获验证\welcome-done"
  ; 卸载页上勾了「连数据一起删」才清 userData；没勾、静默卸载、跳过页面都保留。
  ; 放在这里而不是页面 leave：取消卸载时程序和数据都还在，不会只剩一半。
  ${If} $UnDeleteDataState == ${BST_CHECKED}
    RMDir /r "$APPDATA\截个长 · 捕获验证"
  ${EndIf}
  ; Electron 的 setLoginItemSettings 在 Windows 上写的是 HKCU 下的 Run 项，
  ; 值名形如 electron.app.<应用名>；旧版或者手工写过的可能就直接是应用名，两种都清。
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "${SHORTCUT_NAME}"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "electron.app.${SHORTCUT_NAME}"
!macroend