; build/go-installer.nsi — 截个图安装器（编译候选）
;
; 用途：把 scripts/build-go-installer.ps1 从「已验便携包」复制到 staging 的资源，
;       编译成 per-user 的 NSIS 安装器。仅编译，不实机安装，不进交付区。
;
; 安全契约（与原版 Electron 安装器隔离）：
;   * 固定装到 %LOCALAPPDATA%\Programs\Jiegetu，不接受改目录；/D 指向别处一律拒绝。
;   * 检测到旧版 Electron（0.97.x）或旧 Go 候选（「截个图 Go版」）安装时，提示先卸载旧版（数据保留），不并排安装。
;   * 安装或升级仅接管归属已确认的目录。校验通过后暂存到同级目录，再同卷改名换入，旧目录保留为 .previous-*。
;   * HKCU 卸载键 Software\Microsoft\Windows\CurrentVersion\Uninstall\Jiegetu。
;   * 不碰旧 Electron 版留下的目录、数据、开机自启（electron.app.截个图）。
;   * 卸载时只清自己的东西：程序目录（先验安装记号归属）、自启值
;     Jiegetu.Go.Installed（值指向本目录才删）、桌面/开始菜单「截个图」链接（能确认指向
;     本目录 exe 才删，无法验证就保留）。数据默认保留，只有卸载页勾选后才删
;     %APPDATA%\截个图。

!ifndef STAGE
  !define STAGE "."
!endif
!ifndef VERSION
  !define VERSION "0.0.0"
!endif
!ifndef OUTFILE
  !define OUTFILE "Jiegetu-Setup-x64.exe"
!endif

Unicode true
RequestExecutionLevel user

!include MUI2.nsh
!include nsDialogs.nsh
!include LogicLib.nsh
!include FileFunc.nsh
!include WinMessages.nsh

Name "截个图"
BrandingText "截个图 ${VERSION}"
OutFile "${OUTFILE}"

!define PRODUCT_NAME       "截个图"
!define EXE_NAME           "截个图.exe"
!define UNINSTALL_EXE      "Uninstall 截个图.exe"
!define MARKER_NAME        "jiegetu-go.installed"
!define MARKER_TEXT        "jiegetu-go-installed-v1"
!define UNINSTALL_KEY      "Software\Microsoft\Windows\CurrentVersion\Uninstall\Jiegetu"
!define RUN_KEY            "Software\Microsoft\Windows\CurrentVersion\Run"
!define RUN_VALUE_GO       "Jiegetu.Go.Installed"
!define PROFILE_DIR        "截个图"
!define SHORTCUT_NAME      "截个图"
!define INSTALL_DIR_SUFFIX "Programs\Jiegetu"
!define PROFILE_GATE "Local\Jiegetu.Go.ProfileMaintenance.v1"

!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXE_NAME}"
!define MUI_FINISHPAGE_RUN_TEXT "启动截个图"
!define MUI_FINISHPAGE_RUN_FUNCTION goLaunchApp

!insertmacro MUI_PAGE_WELCOME
Page custom goInfoPage goInfoPageLeave
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_WELCOME
UnInstPage custom un.DataObjectPage un.DataObjectPageLeave
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_UNPAGE_FINISH

; 语言放在页面之后：MUI 的翻译文件用 MUI_WELCOMEPAGE 等宏作条件，页面先展开才会生效。
!insertmacro MUI_LANGUAGE "SimpChinese"

Var UnDeleteDataCheckbox
Var UnDeleteDataState
Var ProfileGate
Var StageDir
Var BackupDir
Var HadTarget
Var ExpectedTarget

!macro AcquireProfileGate
  System::Call 'kernel32::CreateMutexW(p 0, i 0, w "${PROFILE_GATE}") p.r0 ?e'
  Pop $1
  ${If} $0 == 0
  ${OrIf} $1 == 183
    MessageBox MB_OK|MB_ICONSTOP "请先正常退出截个图，或等另一项安装操作结束。" /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
  StrCpy $ProfileGate $0
!macroend

; ============================================================
; 安装
; ============================================================

Function .onInit
  SetShellVarContext current
  ; 固定目录：不接受改目录，更不接受原版目录。
  StrCpy $INSTDIR "$LOCALAPPDATA\${INSTALL_DIR_SUFFIX}"
  !insertmacro AcquireProfileGate

  ; 显式解析 /D=，指向别处（含原版目录）一律拒绝。
  ${GetParameters} $R0
  ${GetOptions} $R0 "/D=" $R1
  ClearErrors
  ${If} $R1 != ""
    StrCpy $R2 $R1
    StrCpy $R3 $R2 1 -1
    ${If} $R3 == "\"
      StrCpy $R2 $R2 -1
    ${EndIf}
    ${If} $R2 != $INSTDIR
      MessageBox MB_OK|MB_ICONSTOP "不支持改到别的目录。$\r$\n截个图固定安装到：$INSTDIR"
      Abort
    ${EndIf}
  ${EndIf}

  Call goValidateInstallDir
  Pop $R0
  ${If} $R0 != "ok"
    MessageBox MB_OK|MB_ICONSTOP "$R0"
    Abort
  ${EndIf}
  Call goLegacyInstallFound
  StrCmp $R8 "yes" 0 go_no_legacy
  MessageBox MB_OK|MB_ICONSTOP "检测到本机装过旧版截个图：$\r$\n$R9$\r$\n$\r$\n请先在「设置 → 应用 → 已安装的应用」里卸载旧版截个图（卸载时可以保留数据），卸载完再重新运行本安装程序。$\r$\n新旧两版同时装着会抢同一个截图热键、各留一个托盘图标。" /SD IDOK
  Abort
go_no_legacy:
FunctionEnd

; 旧版检查：HKCU Uninstall 里 DisplayName 是「截个图」或旧候选「截个图 Go版」的项，
; 且安装位置不是本目录，就当作旧版安装（结果 yes，位置放 $R9）；否则 no。只读，不改任何东西。
Function goLegacyInstallFound
  StrCpy $R8 "no"
  StrCpy $R9 ""
  StrCpy $R7 0
go_legacy_loop:
  EnumRegKey $R6 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall" $R7
  StrCmp $R6 "" go_legacy_done
  IntOp $R7 $R7 + 1
  ReadRegStr $R5 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\$R6" "DisplayName"
  StrCmp $R5 "${PRODUCT_NAME}" go_legacy_check_location
  StrCmp $R5 "截个图 Go版" go_legacy_check_location
  Goto go_legacy_loop
go_legacy_check_location:
  ReadRegStr $R4 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\$R6" "InstallLocation"
  StrCmp $R4 "$INSTDIR" go_legacy_loop
  StrCpy $R8 "yes"
  StrCmp $R4 "" 0 +2
  StrCpy $R4 "（未记录安装位置）"
  StrCpy $R9 $R4
  Goto go_legacy_done
go_legacy_done:
FunctionEnd

; 返回 ok 或拒绝原因。非空目录须同时满足安装登记、完整记号与已装文件。
Function goValidateInstallDir
  ${GetFileAttributes} "$LOCALAPPDATA" "REPARSE_POINT" $R1
  ${If} $R1 != 0
    Push "无法确认本机应用目录未重定向，拒绝安装。"
    Return
  ${EndIf}
  IfFileExists "$LOCALAPPDATA\Programs" 0 go_check_target
  ${GetFileAttributes} "$LOCALAPPDATA\Programs" "REPARSE_POINT" $R1
  ${If} $R1 != 0
    Push "程序目录是链接或无法检查，拒绝安装。"
    Return
  ${EndIf}
  go_check_target:
  StrCpy $HadTarget "absent"
  IfFileExists "$INSTDIR" 0 go_validate_ok
  StrCpy $HadTarget "empty"
  ${DirState} "$INSTDIR" $R0
  ${If} $R0 == -1
    Push "目标路径已存在但不是可用目录：$INSTDIR"
    Return
  ${EndIf}
  ${GetFileAttributes} "$INSTDIR" "REPARSE_POINT" $R1
  ${If} $R1 != 0
    Push "目标路径是链接或重定向，拒绝安装：$INSTDIR"
    Return
  ${EndIf}
  ${If} $R0 == 1
    ReadRegStr $R2 HKCU "${UNINSTALL_KEY}" "InstallLocation"
    StrCmp $R2 "$INSTDIR" 0 go_foreign
    ReadRegStr $R2 HKCU "${UNINSTALL_KEY}" "UninstallString"
    StrCmp $R2 '$\"$INSTDIR\${UNINSTALL_EXE}$\"' 0 go_foreign
    IfFileExists "$INSTDIR\${EXE_NAME}" 0 go_foreign
    IfFileExists "$INSTDIR\${UNINSTALL_EXE}" 0 go_foreign
    IfFileExists "$INSTDIR\${UNINSTALL_EXE}.disabled" go_foreign 0
    ${GetFileAttributes} "$INSTDIR\${MARKER_NAME}" "REPARSE_POINT" $R1
    StrCmp $R1 0 0 go_foreign
    ClearErrors
    FileOpen $R3 "$INSTDIR\${MARKER_NAME}" r
    IfErrors go_foreign
    FileSeek $R3 0 END $R4
    FileSeek $R3 0 SET
    FileRead $R3 $R5
    FileClose $R3
    IfErrors go_foreign
    StrCmp $R4 25 0 go_foreign
    StrCmpS $R5 "${MARKER_TEXT}$\r$\n" 0 go_foreign
    StrCpy $HadTarget "installed"
  ${EndIf}
  Goto go_validate_ok
go_foreign:
  Push "无法确认目标目录属于已安装的截个图，不会覆盖：$INSTDIR"
  Return
go_validate_ok:
  Push "ok"
FunctionEnd

Function goInfoPage
  !insertmacro MUI_HEADER_TEXT "安装位置（固定）" "截个图固定装到当前用户的应用目录，不往系统目录写东西。"
  nsDialogs::Create 1018
  Pop $0
  ${If} $0 == error
    Abort
  ${EndIf}
  ${NSD_CreateLabel} 0 10u 100% 24u "将安装到：$\r$\n$LOCALAPPDATA\${INSTALL_DIR_SUFFIX}"
  Pop $0
  ${NSD_CreateLabel} 0 60u 100% 90u "已安装截个图时，会先校验新文件，再把旧程序保留在同级的 Jiegetu.previous-* 目录。$\r$\n数据目录：$APPDATA\${PROFILE_DIR}（设置、剪贴板历史；卸载时默认保留）"
  Pop $0
  nsDialogs::Show
FunctionEnd

Function goInfoPageLeave
  Call goValidateInstallDir
  Pop $0
  ${If} $0 != "ok"
    MessageBox MB_OK|MB_ICONSTOP "$0"
    Abort
  ${EndIf}
FunctionEnd

Function goLaunchApp
  System::Call 'kernel32::CloseHandle(p $ProfileGate)'
  StrCpy $ProfileGate 0
  ExecShell "open" "$INSTDIR\${EXE_NAME}"
FunctionEnd

Section "安装"
  Call goValidateInstallDir
  Pop $0
  ${If} $0 != "ok"
    MessageBox MB_OK|MB_ICONSTOP "$0" /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
  StrCpy $ExpectedTarget $HadTarget
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File /oname=verifysetup.exe "${VERIFYEXE}"
  File /oname=payload.json "${PAYLOAD}"
  CreateDirectory "$LOCALAPPDATA\Programs"
  System::Call 'kernel32::GetCurrentProcessId() i.r0'
  System::Call 'kernel32::GetTickCount() i.r1'
  StrCpy $StageDir "$INSTDIR.incoming-$0-$1"
  StrCpy $BackupDir "$INSTDIR.previous-$0-$1"
  System::Call 'kernel32::CreateDirectoryW(w "$StageDir", p 0) i.r0'
  StrCmp $0 1 0 go_stage_failed
  SetOverwrite off
  ClearErrors
  SetOutPath "$StageDir"
  IfErrors go_stage_failed
  File "${STAGE}\${EXE_NAME}"
  File /r "${STAGE}\renderer"
  File /r "${STAGE}\core"
  File /r "${STAGE}\assets"
  File /r "${STAGE}\native"
  File /r "${STAGE}\node_modules"
  File /r "${STAGE}\companion"
  ; 安装记号：与 Go 的 installedWelcomeAt 契约一致（ASCII + CRLF，由 build 脚本写死在 staging）。
  File "${STAGE}\${MARKER_NAME}"

  WriteUninstaller "$StageDir\${UNINSTALL_EXE}"
  IfErrors go_stage_failed
  SetOutPath "$PLUGINSDIR"
  ClearErrors
  ExecWait '$\"$PLUGINSDIR\verifysetup.exe$\" $\"$StageDir$\" $\"$PLUGINSDIR\payload.json$\" ${PAYLOADHASH}' $0
  IfErrors go_stage_failed
  StrCmp $0 0 0 go_stage_failed
  Call goValidateInstallDir
  Pop $0
  StrCmp $0 "ok" 0 go_stage_failed
  StrCmp $ExpectedTarget $HadTarget 0 go_stage_failed
  ; 同卷改名，不覆盖同名路径，不删除旧程序。换入失败则先还原旧目录。
  StrCmp $HadTarget "absent" go_promote
  ClearErrors
  Rename "$INSTDIR" "$BackupDir"
  IfErrors go_stage_failed
  ; 旧候选的卸载器按固定目录定位，不能留在备份中供误点。
  StrCmp $HadTarget "installed" 0 go_promote
  Rename "$BackupDir\${UNINSTALL_EXE}" "$BackupDir\${UNINSTALL_EXE}.disabled"
  IfErrors go_restore_dir
go_promote:
  ClearErrors
  Rename "$StageDir" "$INSTDIR"
  IfErrors 0 go_promoted
  StrCmp $HadTarget "absent" go_stage_failed
  StrCmp $HadTarget "installed" 0 go_restore_dir
  ClearErrors
  Rename "$BackupDir\${UNINSTALL_EXE}.disabled" "$BackupDir\${UNINSTALL_EXE}"
  IfErrors go_restore_failed
go_restore_dir:
  ClearErrors
  Rename "$BackupDir" "$INSTDIR"
  IfErrors 0 go_stage_failed
go_restore_failed:
  MessageBox MB_OK|MB_ICONSTOP "新程序换入失败，旧程序未能自动还原，已保留在：$BackupDir" /SD IDOK
  SetErrorLevel 2
  Abort
go_stage_failed:
  MessageBox MB_OK|MB_ICONSTOP "新文件未能校验或换入，原安装未替换。请检查磁盘空间和文件占用。$\r$\n暂存位置：$StageDir" /SD IDOK
  SetErrorLevel 1
  Abort
go_promoted:
  SetOutPath "$INSTDIR"
  ; 首启引导待问标记：Go 读 %APPDATA%\截个图\welcome-pending（存在即弹引导）。
  CreateDirectory "$APPDATA\${PROFILE_DIR}"
  ${GetFileAttributes} "$APPDATA\${PROFILE_DIR}" "REPARSE_POINT" $1
  ${If} $1 == 0
    ; 只创建，不截断已有文件或跟随同名链接。
    System::Call 'kernel32::CreateFileW(w "$APPDATA\${PROFILE_DIR}\welcome-pending", i 0x40000000, i 0, p 0, i 1, i 128, p 0) p.r0'
    ${If} $0 != -1
      System::Call 'kernel32::CloseHandle(p r0)'
    ${EndIf}
  ${EndIf}

  IfFileExists "$SMPROGRAMS\${SHORTCUT_NAME}.lnk" +2 0
  CreateShortcut "$SMPROGRAMS\${SHORTCUT_NAME}.lnk" "$INSTDIR\${EXE_NAME}"
  ClearErrors
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${PRODUCT_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${EXE_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" "$\"$INSTDIR\${UNINSTALL_EXE}$\""
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" "$\"$INSTDIR\${UNINSTALL_EXE}$\" /S"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "截个图"
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
  ${If} ${Errors}
    MessageBox MB_OK|MB_ICONSTOP "程序已换入，但系统卸载登记不完整。请保留安装目录与备份，不要手动删除文件。" /SD IDOK
    SetErrorLevel 3
    Abort
  ${EndIf}
SectionEnd

; ============================================================
; 卸载
; ============================================================

Function un.onInit
  SetShellVarContext current
  ; 从备份目录打开的旧卸载器不能指向当前安装。
  ${If} $INSTDIR != "$LOCALAPPDATA\${INSTALL_DIR_SUFFIX}"
    MessageBox MB_OK|MB_ICONSTOP "请从当前安装目录运行卸载程序。" /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
  !insertmacro AcquireProfileGate
  StrCpy $UnDeleteDataState ${BST_UNCHECKED}
  Call un.ValidateInstallDir
  Pop $0
  ${If} $0 != "ok"
    MessageBox MB_OK|MB_ICONSTOP "$0"
    Abort
  ${EndIf}
FunctionEnd

; 归属确认：目录必须存在、非空、不是重定向，且安装记号内容精确匹配。
; 任一环节确认不了就取消卸载，不删任何东西。
Function un.ValidateInstallDir
  ${DirState} "$INSTDIR" $R0
  ${If} $R0 == -1
    Push "找不到截个图安装目录：$INSTDIR$\r$\n未删除任何文件。"
    Return
  ${EndIf}
  ${If} $R0 == 0
    Push "截个图安装目录是空的，无法确认归属：$INSTDIR$\r$\n未删除任何文件。"
    Return
  ${EndIf}
  ${GetFileAttributes} "$INSTDIR" "REPARSE_POINT" $R1
  ${If} $R1 == 1
    Push "安装目录是链接或重定向，无法确认归属：$INSTDIR$\r$\n未删除任何文件。"
    Return
  ${EndIf}
  IfFileExists "$INSTDIR\${MARKER_NAME}" 0 un_no_marker
  FileOpen $0 "$INSTDIR\${MARKER_NAME}" r
  FileRead $0 $1
  FileClose $0
  ${If} $1 != "${MARKER_TEXT}$\r$\n"
    Push "安装记号内容不符，无法确认目录归属；已取消卸载，未删除任何文件。"
    Return
  ${EndIf}
  Push "ok"
  Return
un_no_marker:
  Push "安装目录里没有截个图安装记号，无法确认归属；已取消卸载，未删除任何文件。"
  Return
FunctionEnd

Function un.DataObjectPage
  !insertmacro MUI_HEADER_TEXT "要连截个图的数据一起删吗？" "不勾就保留：设置、剪贴板历史、便签墙内容和日志都留着。"
  nsDialogs::Create 1018
  Pop $0
  ${If} $0 == error
    Abort
  ${EndIf}
  ${NSD_CreateCheckbox} 0 10u 100% 12u "连这些数据一起删掉（仅截个图的 $APPDATA\${PROFILE_DIR} 目录）"
  Pop $UnDeleteDataCheckbox
  ${NSD_CreateLabel} 0 38u 100% 80u "不勾选就什么都不动，只是把程序本体卸掉。$\r$\n旧 Electron 版留下的数据在 %APPDATA%\截个长 · 捕获验证，本卸载器不会碰它。"
  Pop $0
  nsDialogs::Show
FunctionEnd

Function un.DataObjectPageLeave
  ${NSD_GetState} $UnDeleteDataCheckbox $UnDeleteDataState
FunctionEnd

; 桌面/开始菜单「截个图」链接：只有能读出目标且目标就是本目录的 exe 才删；
; 读不出、指向别处、或 PowerShell 不可用，一律保留。
Function un.DeleteOwnedShortcuts
  StrCpy $0 "$INSTDIR\${EXE_NAME}"
  System::Call 'kernel32::SetEnvironmentVariableW(w "JGC_GO_REMOVE_EXE", w r0) i.r1'
  ${If} $1 != 0
    ExecWait `"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -Command "foreach ($$f in @('Desktop','Programs')) { $$p=Join-Path ([Environment]::GetFolderPath($$f)) '${SHORTCUT_NAME}.lnk'; if (Test-Path -LiteralPath $$p -PathType Leaf) { $$s=(New-Object -ComObject WScript.Shell).CreateShortcut($$p); if ($$s.TargetPath -ieq $$env:JGC_GO_REMOVE_EXE) { Remove-Item -LiteralPath $$p -Force } } }"` $1
    System::Call 'kernel32::SetEnvironmentVariableW(w "JGC_GO_REMOVE_EXE", p 0)'
  ${EndIf}
FunctionEnd

; Return 0 only for a local tree with no reparse points. No files are changed.
Function un.CheckDeleteTree
  Pop $0
  System::Call 'kernel32::SetEnvironmentVariableW(w "JGC_GO_REMOVE_ROOT", w r0) i.r1'
  ${If} $1 == 0
    Push 1
    Return
  ${EndIf}
  StrCpy $1 1
  ExecWait '"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -Command "$$ErrorActionPreference=[Management.Automation.ActionPreference]::Stop; try { $$root=Get-Item -LiteralPath $$env:JGC_GO_REMOVE_ROOT -Force; if ($$root -isnot [IO.DirectoryInfo]) { exit 2 }; for ($$n=$$root; $$n; $$n=$$n.Parent) { if ($$n.Attributes -band 1024) { exit 2 } }; $$q=[Collections.Stack]::new(); $$q.Push($$root); while ($$q.Count) { $$n=$$q.Pop(); if ($$n.Attributes -band 1024) { exit 2 }; if ($$n -is [IO.DirectoryInfo]) { foreach ($$c in $$n.GetFileSystemInfos()) { $$q.Push($$c) } } } } catch { exit 3 }; exit 0"' $1
  System::Call 'kernel32::SetEnvironmentVariableW(w "JGC_GO_REMOVE_ROOT", p 0)'
  Push $1
FunctionEnd

Section "Uninstall"
  Push "$INSTDIR"
  Call un.CheckDeleteTree
  Pop $0
  ${If} $0 != 0
    MessageBox MB_OK|MB_ICONSTOP "无法确认截个图安装目录可安全清理，未删除任何文件。" /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
  ${If} $UnDeleteDataState == ${BST_CHECKED}
    IfFileExists "$APPDATA\${PROFILE_DIR}" 0 data_tree_ok
    Push "$APPDATA\${PROFILE_DIR}"
    Call un.CheckDeleteTree
    Pop $0
    ${If} $0 != 0
      MessageBox MB_OK|MB_ICONSTOP "截个图数据目录含链接或无法检查，未删除任何文件。" /SD IDOK
      SetErrorLevel 1
      Abort
    ${EndIf}
  ${EndIf}
  data_tree_ok:
  SetOutPath "$TEMP"
  ; 自启：只清自己的值，且只在值指向本目录 exe 时清。
  ; 绝不碰日用版的 截个图 / electron.app.截个图。
  ReadRegStr $0 HKCU "${RUN_KEY}" "${RUN_VALUE_GO}"
  ${If} $0 != ""
    StrCpy $1 "$\"$INSTDIR\${EXE_NAME}$\""
    ${If} $0 == $1
      DeleteRegValue HKCU "${RUN_KEY}" "${RUN_VALUE_GO}"
    ${EndIf}
  ${EndIf}

  ; 桌面链接：所有权可确认才删。
  Call un.DeleteOwnedShortcuts

  ; 程序本体：先删卸载器自身，再清空安装目录。
  Delete /REBOOTOK "$INSTDIR\${UNINSTALL_EXE}"
  RMDir /r "$INSTDIR"

  ; 独立卸载键。
  DeleteRegKey HKCU "${UNINSTALL_KEY}"

  ; 数据：默认保留；只有卸载页明确勾选才删 %APPDATA%\截个图。
  ${If} $UnDeleteDataState == ${BST_CHECKED}
    RMDir /r "$APPDATA\${PROFILE_DIR}"
  ${EndIf}
SectionEnd
