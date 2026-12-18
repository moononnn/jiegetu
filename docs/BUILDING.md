# 构建与交付

## 前提

当前只准备 Windows x64 构建，不提供 macOS、Linux 或 ARM64 包。程序 0.98.0 起用 Go + 系统自带的 WebView2 运行时（Windows 10/11 一般已装）跑界面，不再内嵌 Electron。

从源码构建需要：

- Go 1.27.x（`goapp/go.mod` 写的是 1.27.4）；
- Node.js 22 或以上（只用于构建 C# 原生 helper、跑 JS 回归和提供 mediabunny 模块，构建出来的程序运行时不依赖 Node）；
- 本机 .NET Framework 4.x 编译器（`%WINDIR%\Microsoft.NET\Framework64\v4.0.30319\csc.exe`）；
- 构建 WGC helper 另要 Windows 10 SDK 的 `UnionMetadata\Windows.winmd` 与 GAC 里的 `System.Runtime*` 程序集；
- 编安装器需要 NSIS 3（`makensis.exe`，含 `Include\MUI2.nsh`、`nsdialogs.nsh` 与 `Plugins\x86-unicode\nsDialogs.dll`）。脚本会先找 electron-builder 缓存里那份 3.0.4.1，也可以用 `-Makensis` 指定。

脚本只使用本机已有工具，缺少编译器或 SDK 时会直接报错，不自动安装系统组件。

## 从源码运行

```powershell
npm ci                                     # 只为拿到 node_modules/mediabunny（视频导出页用）
cd goapp
go run . -ui ..                            # 直接跑（需要先备好 native/*.exe 与 companion/huapan）
```

正常打包前先把七个原生 helper 构建到 `native/`（`native/*.exe` 不入库）：

```powershell
node scripts/build-gdi-capture.cjs          # native/gdi-capture.exe
node scripts/build-capture.cjs              # native/wgc-capture.exe
node scripts/build-capture.cjs --record     # native/wgc-record.exe
node scripts/build-cursor-tracker.cjs       # native/cursor-tracker.exe（视频指针追踪）
node scripts/build-ocr-helper.cjs           # native/ocr-helper.exe（离线文字识别）
node scripts/build-gif-clipboard.cjs        # native/gif-clipboard.exe（动图文件复制）
node scripts/build-clipboard-helper.cjs     # native/clipboard-helper.exe（剪贴板历史监听）
```

离线文字识别还依赖 Windows 已安装的识别语言，可用 `native/ocr-helper.exe --languages` 查询。

## 便签墙小窗不在公开源码里

便签墙（`companion/huapan/`，`huapan.exe`）是一支单独维护的 Go 程序，随安装包和免安装包一起分发。公开源码没有它的源码和可执行文件：从源码打便携包时如果不提供这支程序，包里就没有便签墙，主程序会记一条 `companion-missing`，其余功能正常。完整打包需要把下面这些放到 `companion/huapan/`（或用 `-HuapanSource <便签墙 Go 源码目录>` 让脚本现场编译）：

- `huapan.exe`（由便签墙源码构建的 Windows x64 程序）
- 出厂空白 `config.json`
- `paper/` 下的纸底素材
- 内容为 `managed-profile-v1` 的标记文件（脚本/安装器会补）

用户自己的常用语和图片始终留在用户目录，不进安装包或源码。

## 测试

```powershell
cd goapp
go vet ./...
go test ./...

cd ..
node --test --test-concurrency=1 "test/*.test.cjs" "test/*.test.mjs"
```

Go 测试覆盖选区换算、长截图、批注、剪贴板库、设置、录制与安装校验器等；Node 测试覆盖共享前端脚本与核心算法。测试通过不代替真实桌面验收：安装、卸载和真机交互应在单独环境里验证，不要用开发机的运行状态冒充干净安装结果。

## 打包：免安装版与安装版

免安装版（一个文件夹，压缩后分发为 `Jiegetu-<版本>-Portable-x64.zip`）：

```powershell
pwsh -File scripts/build-portable.ps1 -OutputDir <不存在或空的新目录>
```

脚本按 `package.json` 的 `version` 给 Go 程序注入版本号（`-X main.appVersion=`），构建 `截个图.exe`（`-s -w -H=windowsgui`，不出控制台窗口），拷贝 `renderer/`、`core/`、`assets/`、七个 `native/*.exe` 与 `node_modules/mediabunny`，并写一份 `使用说明.txt`。`-Trial` 是隔离验收形态（独立 AppData，不迁移旧数据，不能转成安装包），不是发布形态。

安装版：

```powershell
pwsh -File scripts/build-go-installer.ps1 -SourceDir <免安装包目录> -OutputDir <不存在的新目录>
```

脚本把固定清单的载荷复制到 staging、写安装记号 `jiegetu-go.installed`、生成 `payload.json` 并编译 `verifysetup.exe`（`goapp/cmd/verifysetup`），再调 `makensis` 编译 `build/go-installer.nsi`，产出 `Jiegetu-<版本>-Setup-x64.exe`。安装器固定装到 `%LOCALAPPDATA%\Programs\Jiegetu`（当前用户、不可改目录），卸载登记在 `HKCU\...\Uninstall\Jiegetu`；安装/升级前校验载荷哈希，旧目录保留为同级的 `Jiegetu.previous-*`；检测到旧版 Electron（0.97.x）或旧候选安装时提示先卸载旧版（保留数据）。

校验安装器载荷（不运行安装器）：

```powershell
python tools/verify-go-setup.py <安装器输出目录> <免安装包目录>
```

它读 NSIS 压缩块的 CRC、清单、校验器与全部载荷哈希，通过时打印 `PASS: CRC, manifest, verifier and N payload hashes`。校验通过不等于实机安装、升级、卸载已验证。

## 发布文件边界

- 运行包含：`截个图.exe`、`renderer/`、`core/`、`assets/`、`native/*.exe`（七个 C# helper）、`companion/huapan/`（便签墙）、`node_modules/mediabunny`（MPL-2.0 的 `LICENSE` 与 `dist/bundles/mediabunny.mjs`）。安装版另有 `jiegetu-go.installed`（内部文件名沿用自迁移期）。
- 公开源码不含：编译产物（`native/*.exe`）、`companion/huapan/`、`goapp/appicon_windows_amd64.syso`（图标资源目标文件；缺它构建出的程序用默认图标，其余功能正常）、`node_modules/`、测试夹具之外的实验与诊断资料。
- `main/` 是 0.97.x 及更早版本的 Electron 主进程，0.98.0 起不再使用、不参与打包，只留作行为对照与历史追溯。
- 无代码签名时 Windows 会显示未知发布者，不要用关闭系统防护的方式绕过。第三方组件许可见 `THIRD-PARTY-NOTICES.md`。

构建命令成功不等于安装版/免安装版已通过运行验证；每版实际跑过的检查与没跑的见[发布检查表](RELEASE_CHECKLIST.md)。
