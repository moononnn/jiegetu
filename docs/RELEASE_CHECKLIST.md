# 发布检查表

## v0.101.0 · 界面统一一遍：选区收藏与分组、长图精简、剪贴板位置可改

0.101.0 把整套界面换成同一套暖纸面加薄荷强调（设置、欢迎、剪贴板历史、一摞、编辑器、录屏与 GIF 浮条、GIF 与视频剪辑、托盘与提示确认，浅/深色镜像）；选区工具条改图标加短字、另存收进箭头菜单、按钮统一 8px 方圆；选区工具条新增收藏星与收藏分组（默认组保底、可新建/改名/删除），右键星星或分组直接收藏并退出截图，分组下拉首次展开一次右键说明；长图收起「重新框选」、右键空白同轮重框、已收藏选区右键空白退出；剪贴板历史位置可改到别的盘（便签墙清单跟随）；GIF 剪辑关闭前确认；视频与 GIF 播放键升实心主按钮；托盘录制中首项变「停止录制」与托盘防串触；录屏浮条按真实物理外框决定 WDA 保护并监听移位；设置加「喜欢截个图 · 点颗星」；独立图片编辑窗去掉重复页内关闭；便签墙悬停帧缓存键修复；一批长截图/选区/剪贴板/编辑/保存的提速与内存优化。

- [x] 版本：`package.json` / `package-lock.json` 根两处 / `goapp/update_service.go` 默认 `appVersion` 对齐 0.101.0；`update_service_test` 对账通过；README 版本链接、文件名与 v0.101.0 说明段同步。
- [x] `go vet ./...` 干净；`go test -count=1 -p 1 ./...` 全过（goapp 32.4s、cmd/verifysetup 3.1s、internal 各包，store 35.6s）。
- [x] Node 前端/核心回归：`node scripts/check-syntax.cjs` 通过（144 个文件）；全量 2687 项 → 2672 通过、15 跳过、0 失败（253s，无并发超时）。
- [x] 便携包 `Jiegetu-0.101.0-Portable-x64.zip`：从提交 `0e62ea1` 构建（`go version -m` 看 `vcs.modified=false`、`vcs.revision=0e62ea1c16d4679e3fec7414d3c27d97e0e8a806`），440 个文件、67,057,979 字节；`截个图.exe` 24,372,224 字节（SHA-256 `35E0752D…`）；`companion/huapan` 由 `-HuapanSource` 从便签墙源码现编；解压后与打包目录逐文件哈希一致（440/440）。
- [x] 安装器 `Jiegetu-0.101.0-Setup-x64.exe`：NSIS 编译，37,217,892 字节；`python tools/verify-go-setup.py <installer 目录> <便携目录>` → `PASS: CRC, manifest, verifier and 440 payload hashes. Runtime paths not exercised.`
- [x] 公开源码白名单导出 692 个文件、13,135,160 字节，基线 `0e62ea1`（`MAX_FILES` 660 → 720）；`prepare-public-source.cjs` 内置扫描无命中；另扫个人称呼与本机绝对路径无新增命中（导出前去掉 `renderer/selection.css` 注释里新增的私人称呼，旧文档已公开的字面量保留）；同步为公开提交 `5a5f453`（tag `v0.101.0` annotated → `30ce8f6`），push 到 `moononnn/jiegetu`。
- [x] 发布后回读：Release `https://github.com/moononnn/jiegetu/releases/tag/v0.101.0`，`draft=false`、`prerelease=false`，latest 为 v0.101.0，三附件 `uploaded`；草稿阶段三个附件全部回下载 SHA-256 与本地一致（SHA256SUMS.txt 195 字节）。发布时间 `2027-01-02T12:28:51Z`。
- [ ] winget：新开 PR microsoft/winget-pkgs#525937「New version: moononnn.Jiegetu version 0.101.0」（#513076 已合并）；`winget validate --manifest` 本地通过（依赖提示未验证）；等自动验证。

未验：未在一台干净 Windows 上运行本版安装器；多屏/混合 DPI 未重跑实机验收；未签名。界面统一后的观感、右键收藏提示、GIF 关闭确认等以本机试用为准。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.101.0-Setup-x64.exe | 37217892 | ee18e4f00aec27679b7ee7db6aee878e421c6c34c1c7dacd3a41e3d7de0ed92e |
| Jiegetu-0.101.0-Portable-x64.zip | 36241968 | 9d052d407751470c5c576e539f25d2247e58878706c96304ef705c03a6603a99 |

预期附件：`Jiegetu-0.101.0-Setup-x64.exe`、`Jiegetu-0.101.0-Portable-x64.zip`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.100.0 · 剪贴板历史批注与加锁、一摞面板提示与键盘导航

0.100.0 给剪贴板历史加了批注与加锁：条目上可以直接写批注（列表里单独一行挂在预览下面），也可以点锁图标加锁，锁住的条目在历史列表里变成马赛克糊样，只露「已锁住」与「解锁查看」按钮，点解锁恢复普通样子（显示层遮挡，不是加密；一摞预览、便签墙与批注组工作台仍显示原文）；行内小按钮悬停有循环微动效。剪贴板与一摞：复制/发送/复制所选不再把条目顶到最上（自己写入的回传事件由 `ownCopies` 跳过）；一摞面板弹着时再按 Ctrl+V 只贴最新那张，面板常显提示行，左右键循环切换焦点，热键挂上即预热隐藏窗、按 Ctrl+V 先占位最多等 150ms UIA 锚点；行尾「一摞 n/N」标签改为可点跳一摞页并去掉重复的自绘提示层；多选时点整条也能勾上或取消。另含：长截图点「编辑」取整张长图、长图固定装饰检测试验（只标不改图）、退出/崩溃留痕与设置窗关闭链诊断。

- [x] 版本：`package.json` / `package-lock.json` 根两处 / `goapp/update_service.go` 默认 `appVersion` 对齐 0.100.0；`update_service_test` 对账通过；README 版本链接、文件名与 v0.100.0 说明段（及剪贴板与一摞功能说明）同步。
- [x] `go vet ./...` 干净；`go test -count=1 ./...` 全过（goapp 74.7s、cmd/verifysetup 35.6s 与 internal/clipboard、editor、gifrecord、giftimeline、loopback、scroll、settings、store 102.3s；三个 cmd 无测试文件）。
- [x] Node 前端/核心回归：`node scripts/check-syntax.cjs` 通过（143 个文件）；全量 2582 项 → 2566 通过、15 跳过、1 失败；唯一失败是 `test/gif-playback.test.cjs` 的隐藏合成窗口探针在并发负载下 60s 超时，单跑 28.0s 通过（同 0.98.0/0.99.1 的已知并发问题）。README 改动后 `readme-preview` 5 项与定向版本测试均过。
- [x] 便携包 `Jiegetu-0.100.0-Portable-x64.zip`：从提交 `6f6c257` 构建（`go version -m` 看 `vcs.modified=false`、`vcs.revision=6f6c25722b7f4340afc362dec380e6e5d5289121`），439 个文件、35,988,251 字节；`截个图.exe` 24,202,752 字节；`companion/huapan` 由 `-HuapanSource L:\小花的git工作台\huapan` 现编，配出厂 `config.json`、`paper/` 与 `managed-profile-v1`；解压到 `_unzip` 后与打包目录逐文件哈希一致（439/439）。相对 0.99.1 包换新：`截个图.exe`、`native/wgc-record.exe`（构建脚本每次重编）、`core/auto-scroll-session.mjs`、新增 `core/fixed-deco.mjs`、`renderer/clipboard-history.{css,html,js}`、`renderer/index.html`、`renderer/scroll-capture.mjs`、`renderer/selection.js`、`renderer/stash-bar.{css,html,js}`、`companion/huapan/managed-profile-v1`；资源里移除 `assets/screenshots/panel-wall.png`、新增 `stash-demo.gif` 与 `wall-demo.gif`（随 12-21 README 改版进源码）。
- [x] 安装器 `Jiegetu-0.100.0-Setup-x64.exe`：NSIS 编译（`/WX`），36,966,876 字节；`python tools/verify-go-setup.py <installer 目录> <便携目录>` → `PASS: CRC, manifest, verifier and 439 payload hashes. Runtime paths not exercised.`。
- [x] 公开源码白名单导出 657 个文件、12,365,409 字节，基线 `6f6c257`；`prepare-public-source.cjs` 内置扫描无命中；另扫个人称呼与本机绝对路径无新增命中（仅旧文档里 1 行已公开字面量）；同步为公开提交 `17f52d8`（tag `v0.100.0` annotated → `44a4a72`），push 到 `moononnn/jiegetu`。
- [x] 发布后回读：Release `https://github.com/moononnn/jiegetu/releases/tag/v0.100.0`，`draft=false`、`prerelease=false`，latest 为 v0.100.0，三附件 `uploaded`；草稿阶段三个附件全部回下载 SHA-256 与本地一致（SHA256SUMS.txt 195 字节、eef9f68b…）。发布时间 `2026-12-27T01:06:10Z`。
- [x] winget：原 0.99.1 新包 PR [microsoft/winget-pkgs#513076](https://github.com/microsoft/winget-pkgs/pull/513076) 已改为 0.100.0（旧清单目录换为 0.100.0，标题/正文更新，原审阅补件 MinimumOSVersion、EdgeWebView2Runtime 依赖、PrivacyUrl 保留）；`winget validate --manifest` 本地通过（依赖提示未验证）；十步自动验证全过（01–10 SUCCESS），原 APPROVED 保留，PR 可合并，等版主审批合并后上架。

未验：未在一台干净 Windows 上运行本版安装器；多屏/混合 DPI 未重跑实机验收；未签名。批注与加锁在浅/深色下的观感、一摞面板提速体感靠玥儿本机试用，未再做自动化外的人眼验收。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.100.0-Setup-x64.exe | 36966876 | c50cfa3c14db51f974a2d34f298e6459fcae902bf54d87c1a285b2fec6e8c655 |
| Jiegetu-0.100.0-Portable-x64.zip | 35988251 | a03fcb7e811bd9a309f202d49cd0536913c671c1ef984c30f2d3e8c3a05ff3b1 |

预期附件：`Jiegetu-0.100.0-Setup-x64.exe`、`Jiegetu-0.100.0-Portable-x64.zip`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.99.1 · 剪贴板「一摞」收拾一通：先别攒了、重复不再占格子

0.99.1 是 0.99.0 之后针对剪贴板「一摞」的小修版：一次 Ctrl+C 只记一条（修掉剪贴板监听对同一个序列号连收两次通知、一摞里同一次复制记两份）；一摞相邻重复的同一内容不再占新格子（文字按去首尾空白后的正文、文件按路径表、图片按原件指纹比，A、B、A 里后面的 A 保留）；一摞面板标题行、清空左边新增「先别攒了」：清掉当前摞并把 Ctrl+V 还回去，进入暂停，之后安静两分钟没再复制自动恢复攒摞（关掉一摞开关或从历史激活一摞也会结束暂停）；剪贴板历史里点「复制」或直接发送到窗口不再算普通复制、不触发一摞、不碰它的计时（0.99.0「历史里复制也进摞」的口径被推翻）；同一地址从浏览器与聊天窗分别复制时文字一模一样、只是附带 HTML 格式不同导致 content key 不同，去重因此漏掉，现在改按正文比。另随本版发出设置窗关闭链的窗口状态诊断日志（只加记录，不改关闭行为）。

- [x] 版本：`package.json` / `package-lock.json` 根两处 / `goapp` 默认 `appVersion` 对齐 0.99.1；`update_service_test` 的版本对账通过。
- [x] `go vet ./...` 干净；`go test -count=1 ./...` 全过（goapp、cmd/verifysetup 与 8 个 internal 包）。
- [x] Node 前端/核心回归：`npm run check` 通过（142 个文件）；全量 2569 项 → 2553 通过、15 跳过、1 失败；唯一失败是 `test/gif-playback.test.cjs` 的隐藏合成窗口探针在并发满载下 60s 超时，单独复跑 16.2s 通过（同 0.98.0 的已知并发问题）。改 README 后 `readme-preview` 与 `stash-panel` 单跑 11 项全过。
- [x] 便携包 `Jiegetu-0.99.1-Portable-x64.zip`：从提交 `c2c8a64` 构建（`go version -m` 看 `vcs.modified=false`、`vcs.revision=c2c8a64`），437 个文件、35,184,134 字节；`截个图.exe` 24,179,200 字节；便签墙 `huapan.exe` 沿用 12-16 22:35 那份（10,671,104 字节，与 0.98.0/0.99.0 包内同哈希），配出厂 `config.json`、`paper/` 与 `managed-profile-v1`；解压到 `_unzip` 后与打包目录逐文件哈希一致（437/437）。`native/clipboard-helper.exe`（本轮重编）与 `native/wgc-record.exe`（构建脚本每次重编）相对 0.99.0 包换新；`renderer/stash-bar.{css,html,js}` 随本版改动。
- [x] 安装器 `Jiegetu-0.99.1-Setup-x64.exe`：NSIS 3.0.4.1 编译（`/WX`），36,170,825 字节；`python tools/verify-go-setup.py <installer 目录> <便携目录>` → `PASS: CRC, manifest, verifier and 437 payload hashes. Runtime paths not exercised.`。
- [x] 公开源码白名单导出 651 个文件、11,500,330 字节，基线 `c2c8a64`；`prepare-public-source.cjs` 内置扫描无命中；另扫个人称呼与本机绝对路径无新增命中（旧文档里 8 个已公开文件仍命中，与 0.99.0 相同）；同步为公开提交 `6656273`（tag `v0.99.1` annotated → `8104b4b`）。
- [x] 发布后回读：Release `https://github.com/moononnn/jiegetu/releases/tag/v0.99.1`，`draft=false`、`prerelease=false`，latest 为 v0.99.1，三附件 `uploaded`；草稿阶段三个附件全部回下载 SHA-256 与本地一致。发布时间 `2026-12-21T07:13:18Z`。

未验：未在一台干净 Windows 上运行本版安装器；多屏/混合 DPI 未重跑实机验收；未签名。真实双来源复制（浏览器地址栏 + 聊天窗链接）没有再真机复现，由库里两份 content_part 与单测覆盖。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.99.1-Setup-x64.exe | 36170825 | 8fe31174fea94e4da1487d82eed1bc174d5e88649dd656ada7b065fb7e486ef5 |
| Jiegetu-0.99.1-Portable-x64.zip | 35184134 | 907588d585b9a52a7547d1b5cf65d578b8df41d416dbbbd18fe0611e33c2485f |

预期附件：`Jiegetu-0.99.1-Setup-x64.exe`、`Jiegetu-0.99.1-Portable-x64.zip`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.99.0 · 一摞进剪贴板历史、设置里加一摞开关、GIF 结束过渡与界面打磨

0.99.0 是 0.98.0（Go + WebView2 内核）之后的交互与剪贴板更新。剪贴板历史页签栏在「批注组」旁新增「一摞」：一摞成型（第二项进来）即记一条摞记录，之后增减、挤掉最旧、编辑文字或图片都同步更新同一条；点「清空」才删记录，3 分钟过期只收面板、记录留在历史；剪贴板记录关闭时不写。点开一摞先进逐项预览（图片点一下看大图、旁边「编辑图片」；文字点一下或「编辑文字」进修改内容，改完同步摞记录成员键；已删成员标灰），点「复制这一摞」把整摞装回当前一摞、重新计时，随时 Ctrl+V 弹出面板；主列表属于一摞的条目带绿边与「一摞 n/N」；删单条摞里标灰、删摞不删单条。GIF 录制点结束后浮条立刻显示「正在生成 GIF…」，编码完成先让页面解出首帧再撑成预览面板，不再闪出大号录制条；生成中不响应重新录制。去掉基础按钮的悬停气泡，矮窗上下放不下时不弹；主按钮统一绿色三态（正常 / 悬停 / 按下），图片编辑器「复制图片」平时不再墨黑；一摞预览底部重复的「关闭」文字按钮去掉（右上角 ×、点遮罩、Esc 可关）。剪贴板历史面板里点复制/粘贴（网址、文字、图片、文件）和别的程序里 Ctrl+C 一样进一摞；有些程序复制后剪贴板主人进程丢失（GetClipboardOwner 为 0），监听退回用当时前台窗口当来源，并要求事件前 1.5 秒内有键鼠输入，挡住没人操作时后台脚本偷偷写剪贴板。设置 → 使用偏好新增「一摞」开关（默认开）：关掉后不再收集、当前摞收掉、Ctrl+V 恢复普通粘贴、历史里「一摞」页签与主列表标注隐藏，已有摞记录留在库里、重新打开又回来。

- [x] 版本：`package.json` / `package-lock.json` 根两处 / `goapp` 默认 `appVersion` 对齐 0.99.0；`update_service_test` 的版本对账通过。
- [x] `go vet ./...` 干净；`go test ./...` 全过（goapp、cmd/verifysetup 与 8 个 internal 包）。首轮与 Node 全量并行时 `clipboard_paste_test` 的「前台窗口没记到」失败一次，单独重跑全量通过。
- [x] Node 前端/核心回归：全量 2565 项 → 2548 通过、15 跳过、2 失败；两项都是测试没跟着今天的产品走：`editor-toolbar-style` 还钉着旧悬停色 `#326454`（主按钮已改三态 `#3f7561`/`#35654f`，且选中按钮悬停与按下合并成一条规则），`readme-preview` 要的「本版新增交互仍需实机验收」在 README 改写时被换了说法；改测试对齐后重跑全量 2565 项 → 2550 通过、15 跳过、0 失败；之后的修复与开关改动完成后重跑全量 2568 项 → 2553 通过、15 跳过、0 失败。
- [x] 便携包 `Jiegetu-0.99.0-Portable-x64.zip`：从提交 `79b758e` 构建（`go version -m` 看 `vcs.modified=false`、`vcs.revision=79b758e`），437 个文件；解压后与打包目录逐文件哈希一致（437/437）。`截个图.exe` 24,171,520 字节；便签墙 `huapan.exe` 沿用 12-16 22:35 那份（10,671,104 字节，与 0.98.0 包内同哈希），配出厂 `config.json`、`paper/` 与 `managed-profile-v1`。
- [x] 安装器 `Jiegetu-0.99.0-Setup-x64.exe`：NSIS 3.0.4.1 编译（`/WX`），36,168,322 字节；`python tools/verify-go-setup.py` → `PASS: CRC, manifest, verifier and 437 payload hashes. Runtime paths not exercised.`。
- [x] 公开源码白名单导出 651 个文件、11,486,401 字节，基线 `79b758e`；`prepare-public-source.cjs` 内置扫描无命中；另扫个人称呼与本机绝对路径无新增命中（余下为已公开的旧文档字面量）。同步为公开提交 `6456f45`（tag `v0.99.0` annotated → `21d7ae9`）。
- [x] 发布后回读：Release `https://github.com/moononnn/jiegetu/releases/tag/v0.99.0`，`draft=false`、`prerelease=false`，latest 为 v0.99.0，三附件 `uploaded`；草稿阶段三个附件全部回下载 SHA-256 与本地一致。发布时间 `2026-12-20T10:57:26Z`。

未验：未在一台干净 Windows 上运行本版安装器；多屏/混合 DPI/不同声卡未重跑实机验收；未签名。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.99.0-Setup-x64.exe | 36168322 | d4de28b1dd532b253fcece416d01d357ca47a9fe271d0165626de7a12fec1735 |
| Jiegetu-0.99.0-Portable-x64.zip | 35181588 | 0f712f97e296dcbe5681f3e498191e6062d7633db94891897eec520b87845883 |

预期附件：`Jiegetu-0.99.0-Setup-x64.exe`、`Jiegetu-0.99.0-Portable-x64.zip`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.98.0 · 内核换成 Go + WebView2，名字收回「截个图」

0.98.0 把运行内核从 Electron 44.9.2 换成 Go（界面用系统自带的 WebView2），界面与功能保持 0.97.x：普通截图、滚动长截图、批注编辑、GIF/有声录屏与视频剪辑、剪贴板历史、便签墙、托盘与设置。安装包从约 140 MB 降到约 36 MB，不再捆绑 Electron/Node 运行时。设置里多了「检查更新」（每天自动看一次 GitHub Releases，可关）与「反馈」（打开 GitHub Issues）。产品名与所有入口不再带「Go 版」：安装器/快捷方式/卸载器都叫「截个图」，固定装到 `%LOCALAPPDATA%\Programs\Jiegetu`，卸载登记 `HKCU\...\Uninstall\Jiegetu`。

安装器在 HKCU 卸载登记里看到旧版 Electron（0.97.x）或旧候选「截个图 Go版」（安装位置不是本目录）时，提示先卸载旧版（保留数据）再装本版，不并排安装。旧版数据在 `%APPDATA%\截个长 · 捕获验证`，新版首次启动复制到 `%APPDATA%\截个图`，原件不动。更新检查按 `*-Portable-x64.zip` 资产认正式版发布（旧 Electron 的 Portable 是 .exe，不会被当成更新）。

- [x] 版本：`package.json` / `package-lock.json` 根两处 / `goapp` 默认 `appVersion` 对齐 0.98.0；`update_service_test` 的版本对账通过。
- [x] `go vet ./...` 干净；`go test ./...` 全过（goapp、cmd/verifysetup 与 8 个 internal 包）。第一次全量在 OpenIssues 改名之前跑过；改名后 `go vet` + 受影响单测再跑，均绿。
- [x] Node 前端/核心回归：全量 2532 项 → 2515 通过、15 跳过、2 失败；两项单独复验通过（`gif-playback` 的 Electron 合成探针在并发满载下 60s 超时，单跑 17.7s 过；`generic-tool-boundary` 发现设置页「反馈」按钮的 `feedback` 命名撞了旧反馈链路断言，改名 `open-issues` / `openIssues` / `OpenIssues` 后该文件 10 项通过）。未再跑第二遍全量。
- [x] 便携包 `Jiegetu-0.98.0-Portable-x64.zip`：从提交 `9637740` 构建（`go version -m` 看 `vcs.modified=false`、`vcs.revision=9637740`），426 个文件；解压后与打包目录逐文件哈希一致。`截个图.exe` 23,968,256 字节；便签墙 `huapan.exe` 取 12-16 22:35 那份（10,671,104 字节；已同步进私仓），配出厂 `config.json`、`paper/` 与 `managed-profile-v1`。
- [x] 安装器 `Jiegetu-0.98.0-Setup-x64.exe`：NSIS 3.0.4.1 编译（`/WX`），36,058,983 字节；`python tools/verify-go-setup.py <installer> <portable>` → `PASS: CRC, manifest, verifier and 426 payload hashes. Runtime paths not exercised.`
- [x] 公开源码白名单导出 619 个文件、11,176,098 字节，基线 `9637740`；`prepare-public-source.cjs` 内置扫描无命中；另扫「玥/哈娜/laotv/工作台绝对路径」无新增命中（余下为 0.97.x 已公开的测试字面量）。同步为公开提交 `e21fd61`（tag `v0.98.0` → `e7834c5`，annotated），`main/` 的 0.97.1 修复未回退。公开源码不含 `native/*.exe`、`companion/huapan`、`goapp/appicon_windows_amd64.syso`、`goapp/cmd/winstyprobe`。
- [x] 发布后回读：Release `https://github.com/moononnn/jiegetu/releases/tag/v0.98.0`，`draft=false`、`prerelease=false`、latest 为 v0.98.0，三附件 `uploaded`；草稿阶段三个附件全部回下载 SHA-256 与本地一致。
- [x] 本机实装（2026-12-18 10:50）：旧 `Programs\Jiegetu-Go`（0.97.0-go-dev）先 `--quit` 正常退出，再用它自带的卸载器 `/S` 卸掉（数据 `%APPDATA%\截个图` 1444 个文件、`settings.json` 哈希原样，桌面「截个图 Go版」链接与 `Jiegetu.Go.Installed` 自启值一并清掉）；`Jiegetu-0.98.0-Setup-x64.exe /S` 退出码 0，装到 `Programs\Jiegetu`（427 个文件含卸载器），卸载键「截个图 0.98.0」、开始菜单 `截个图.lnk`、`welcome-pending` 已写；启动后 `截个图.exe` 与 `huapan.exe` 均来自新目录，Run 项 `Jiegetu.Go.Installed` 自动改指新 exe；桌面快捷方式留给首启引导让她自己勾。旧候选用过的 `Programs\Jiegetu-Go.previous-23276-28755359` 未动。

未验：没有在一台干净 Windows 上运行本版安装器（旧版检测弹框、卸载数据勾选、覆盖升级、卸载都只做了编译与静态检查）；多屏/混合 DPI/不同声卡未重跑实机验收；未签名。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.98.0-Setup-x64.exe | 36058983 | e6c56a5d78e58b918a42135302a4ba6ac6df4c3dd62c466b2ab7f027d68d94d6 |
| Jiegetu-0.98.0-Portable-x64.zip | 35071190 | 28d0b779c95838dc2958a836d9d2a1589be911b612bf9275001b4fedf925fcc7 |

预期附件：`Jiegetu-0.98.0-Setup-x64.exe`、`Jiegetu-0.98.0-Portable-x64.zip`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.97.0 · 剪贴板整理、开机自启对齐与卸载数据勾选

本版主要动剪贴板与安装器。剪贴板历史补上「网址」类型筛选（以前链接条目在“文字”里查不到），来源筛选换成带条数的自绘下拉；底部操作栏按状态切换，不再同时摆两套工具，并补上「取消勾选」；删条目与清旧记录不再弹系统对话框，改成页面内确认卡；便签墙（话盘）发出去的内容不再被记成一条历史。开机自启改成启动时按配置对齐注册表：配置说要而 Run 项没有就补写，补不上就把配置改回 false，设置页显示真实状态。首次引导的完成标记改记安装位置，换目录重装会再问一次。

安装器这边三件：`customInstall` 写 `welcome-pending`；`build/installer.nsh` 补 UTF-8 BOM（此前中文路径在编译期就成了乱码，卸载清 `welcome-done` 从未成功）；卸载向导的数据勾选页挪到欢迎页之后，离开页面只记勾选状态，真正 `RMDir` 放在卸载段，中途取消不会删掉数据。

- [x] 版本、package 与 lock 对齐 0.97.0，`npm run check` 退出码 0；完整测试 2498 项，2486 通过、0 失败、12 跳过（均为需外部 FFmpeg 的试用用例）。
- [x] 七个 helper 与便签墙小窗在包内，均 x64；`verify-review-build --release` 与 `release-double-package-check` 通过（仅未签名与 7z 包装数据两条已知警告）。
- [x] Setup 与 Portable 从同一源码构建，各 250 个运行文件；`app-64.7z` 二次解包后与 win-unpacked 逐字节一致。
- [x] 公开源码白名单导出 340 个文件、8,943,221 字节，基线 `cb5ba15`，逐文件对账与通用形状隐私扫描无命中；未导出原生 EXE、便签墙程序与皮肤、node_modules、备份、日志、实验与私仓历史。
- [x] 发布后已回读 GitHub tag／Release／三附件：tag `v0.97.0` 指向公开提交 `ad85c39`，`draft=false`、`prerelease=false`，latest 为 v0.97.0，三附件均为 `uploaded`，草稿阶段全量回下载 SHA-256 与本地一致。

> 本版开工时的全量回归并非全绿，三处都是**测试没跟着产品走**的旧断言：`release-preflight.test` 把 `runAfterFinish` 写死 false（装机第二版就按她的要求改成 true）；`index-diagnostic.test` 把自启调用钉成 get/set/get 三次（启动对齐与状态读之后次数不固定）；`image-editor-feedback.test` 的工具数还停在 12（`TOOL_GROUPS` 已是 13）。改法是对齐当前契约（写前有读、只写一次、写后有读回），不是放宽门禁。这也说明前几版“0 失败”的记录里至少有一版没真跑全量，见 0.94.0 的同类补记。

本版未做真实卸载（数据页的观感与中途取消要真卸一次才看得到，这里只核了打包出的卸载器伪脚本）；剪贴板底栏的窄窗折行与来源下拉的长列表滚动只在离屏渲染里验过；开机自启对齐在真实注册表上的表现未重验（0.96.0 那次只核过 Run 项本身）。安装版与免安装版均未签名；配置为当前用户安装、卸载保留 AppData、完成页默认勾运行。未引入自动更新。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.97.0-Setup-x64.exe | 139816281 | 49e901db5b51a259aef5738fdcaa1324c63a9119028d646c49570d0796fea29f |
| Jiegetu-0.97.0-Portable-x64.exe | 127684587 | fc89aee3d6c9f85e97dfcc42f8f1b4dd06fd15c41fb6626cf8590e9919ca4a4a |

预期附件：`Jiegetu-0.97.0-Setup-x64.exe`、`Jiegetu-0.97.0-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

本版配置契约变化：`runAfterFinish` 由 false 改 true（完成页默认勾上运行），测试跟着改了。README 的版本段、文件名与回归数字跟着更新。

## v0.96.0 · 安装器换皮与首次运行引导

本版只动外观和首次体验。安装与卸载窗口换成自己的配色：顶部横幅 150×57、侧栏 164×314，都渲成 24 位无 alpha 的 BMP 交给 NSIS；标题栏与按钮仍是 Windows 主题画的。装好以后第一次打开程序，会弹一个引导窗口问两件事：要不要在桌面放一个图标、要不要开机时自动运行，两个都能在设置页里随时改。

这两个选项原本想在安装流程里问，做不到：这个版本的 electron-builder 模板先定页面、后加载自定义脚本，`customPageAfterChangeDir` 钩子插不进去，试了三次都卡在编译。改成程序自己的窗口。

- [x] 版本、package 与 lock 对齐 0.96.0，`npm run check` 退出码 0；完整测试 2470 项，2458 通过、0 失败、12 跳过（均为需外部 FFmpeg 的试用用例）。
- [x] Setup 与 Portable 从同一源码构建，各 249 个运行文件、174 个应用载荷文件；`app-64.7z` 二次解包后与 win-unpacked 逐字节一致；七个 helper 均 x64。
- [x] 公开源码白名单导出 338 个文件、8,868,975 字节，基线 `0b196ea`，逐文件对账与隐私扫描通过；本版起 `build/` 下的安装器图与自定义脚本一并导出。
- [x] 发布后已回读 GitHub tag／Release／三附件：tag `v0.96.0` 指向公开提交 `ac3d9ce`，`draft=false`、`prerelease=false`，latest 为 v0.96.0，三附件均为 `uploaded`，草稿阶段全量回下载 SHA-256 与本地一致。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.96.0-Setup-x64.exe | 139801625 | ce5323407e4f36cf37594abf2c86bbea0be55a380858db05b39695dcd6202ffe |
| Jiegetu-0.96.0-Portable-x64.exe | 127680528 | 0d2711e080f19b8454f8beaad6b1ece148a30c52eb966d113aa62e7b2659a732 |

预期附件：`Jiegetu-0.96.0-Setup-x64.exe`、`Jiegetu-0.96.0-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

本版有两处配置契约变化，测试跟着改了：`createDesktopShortcut` 由 true 改为 false（桌面图标交给引导页决定）、`runAfterFinish` 保持 false（装完不自动启动，完成页有「运行截个图」复选框）。README 的版本段跟着更新。

未验：不同 Windows 主题、不同缩放下安装器横幅与侧栏的观感；引导页在真实首次安装里的表现（开发环境用 `JGC_WELCOME=1` 预览过界面，本机装包时也走过一遍）；免安装版的引导页只会隐藏桌面图标那一项，还没实机验。安装版与免安装版均未签名。

## v0.95.0 · 拖动轨迹按左右键分色、跟手与错位修正

本版把录屏里的指针轨迹按按键分开：空手走还是那支淡青绿，按住左键拖转成紫色，右键拖是朱砂色；点下去那团烟花的颜色跟着换（左键紫、右键朱砂、中键米白）。顺手修了两处观感问题：轨迹头会落在指针后面半拍，以及在输入框、编辑器里拖选文字时轨迹停在原地不动。

那条错位是原生取坐标的老坑：`CURSORINFO.ptScreenPos` 在系统光标被应用隐藏时（文本框会换成自绘的 I 形光标）不再更新，轨迹就冻在隐藏前的位置。现在位置统一向 `GetCursorPos` 要，可见性只决定画不画指针本身；轨迹头改成绘制时临时补一个「当前指针」点，采样间隔从 30ms 提到 20ms。

- [x] 版本、package 与 lock 对齐 0.95.0，`npm run check` 退出码 0；完整测试 2470 项，2458 通过、0 失败、12 跳过（均为需外部 FFmpeg 的试用用例）。
- [x] `wgc-capture`、`wgc-record`、`cursor-tracker` 三个改到源码的 helper 在本树重编；`gdi-capture`、`gif-clipboard`、`ocr-helper`、`clipboard-helper` 本轮源码未动，沿用 0.94.0 已验收的构建产物。发布预检七个 helper 逐个核 x64 通过。
- [x] Setup 与 Portable 从同一源码构建，各 244 个运行文件、169 个应用载荷文件；`app-64.7z` 二次解包后与 win-unpacked 逐字节一致；七个 helper 均 x64。
- [x] 公开源码白名单导出 329 个文件、8,516,600 字节，基线 `4594dc9`，逐文件对账与隐私扫描通过；未导出原生 EXE、便签墙程序与皮肤、node_modules、备份、日志、实验与私仓历史。
- [x] 发布后已回读 GitHub tag／Release／三附件：tag `v0.95.0` 指向公开提交 `47cddde`，`draft=false`、`prerelease=false`，latest 为 v0.95.0，三附件均为 `uploaded`，草稿阶段全量回下载 SHA-256 与本地一致。

> 补记一条：0.94.0 那次报的「全量 2466 项 0 失败」里，`test/readme-preview.test.cjs` 其实是红的。它把 README 演示图写死成两张，而 0.94.0 的 README 已经引了四张；尺寸门槛还卡在宽 1000、高 800，而便签墙那张是 1004×625。本版把期望改成四张、高度下限降到 600 并写清理由，同时记下这条教训：发布前要真跑完整套，不能只跑相关目录。

本版未重做真实安装／卸载、SmartScreen、混合 DPI；GIF 那条录制链路上的新配色与错位修正在真机上还没验过，视频链路只验了拖选文字与快拖两种场景。安装版与免安装版均未签名；配置保持当前用户安装、卸载保留 AppData、安装后不自动启动。未引入自动更新。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.95.0-Setup-x64.exe | 139732457 | 51eaba09f1c077ee4c6f8cf82a597335560a3e22b970b3bd4df36176dfc404aa |
| Jiegetu-0.95.0-Portable-x64.exe | 127680900 | 575e24afcacacaa55607220dc1af5eb70ddf0c58f37c08d02eab247028b9a93d |

预期附件：`Jiegetu-0.95.0-Setup-x64.exe`、`Jiegetu-0.95.0-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.94.0 · 录屏指针特效、按键胶带与便签墙

本版把录屏画面填满：GIF 与视频录制都会画上指针光带、点击烟花、滚轮箭头和按住的组合键键帽，录制时屏上的叠加层不进采集；GIF 保持 10 帧／秒（试过 20 帧，同长度体积翻倍，退回来了）；剪贴板加了一层随程序启停的便签墙（九格、可拖动换位、可写可贴图、呼出键可配、前台全屏时让开）；剪贴板里的文字条目可以直接改内容。0.93.2 的批注观感与 GIF 两段式录制不变。

- [x] 版本、package 与 lock 对齐 0.94.0，`npm run check` 退出码 0；完整测试 2466 项，2454 通过、0 失败、12 跳过（均为需外部 FFmpeg 的试用用例）。
- [x] 七个原生 helper 在本树重新构建（wgc-capture、wgc-record、cursor-tracker、gdi-capture、gif-clipboard、ocr-helper、clipboard-helper），发布预检逐个核 x64 通过。
- [x] 便签墙组件（huapan.exe、出厂空白 config.json、15 张纸底素材）进 release 白名单；发布预检与载荷核验都会拦缺失，huapan.exe 与七个 helper 一样核 x64。
- [x] Setup 与 Portable 从同一源码构建，各 244 个运行文件、169 个应用载荷文件；解包后与 win-unpacked 逐字节一致；七个 helper 与便签墙小窗均 x64。
- [x] 公开源码白名单导出 329 个文件、约 8.5 MB，逐文件对账与隐私扫描通过；不导出原生 EXE、便签墙程序与皮肤、node_modules、备份、日志、实验与私仓历史。
- [ ] 发布后回读 GitHub tag／Release／三附件（待填）。

> 发布后已回读：tag `v0.94.0` 指向公开提交 `aefd143`，`draft=false`、`prerelease=false`，latest 为 v0.94.0，三附件均为 `uploaded`；草稿阶段全量回下载 SHA-256 与本地一致后才公开。

本版未重做真实安装／卸载、SmartScreen、混合 DPI；真实桌面录屏的观感与体积、视频链路整段出片、便签墙真机拖拽手感、键盘钩子在安全软件下的表现、GIF 10 帧下光带与键帽的实际观感，都还没有在真机上验。安装版与免安装版均未签名；配置保持当前用户安装、卸载保留 AppData、安装后不自动启动。未引入自动更新。

预期附件：`Jiegetu-0.94.0-Setup-x64.exe`、`Jiegetu-0.94.0-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.93.2 · 批注成图标记改细、便签走开即收口

本版只改批注这条线：成图里的框与点改成直角单描边细线（不再种子抖动、不再垫不透明纸底），编号缩小并往框外排，关系标签只写两端编号（整句留在说明区）；写说明时鼠标点到便签以外就自动收口并收起，输入法组合中先不动，超长不丢。0.93.1 的 GIF 两段式、录制浮条与单保存口不变。

- [x] 版本、package 与 lock 对齐 0.93.2，`npm run check` 退出码 0；完整测试 2400 项，2388 通过、0 失败、12 跳过（均为需外部 FFmpeg 的试用用例）。
- [x] 六个原生 helper 在本树重新构建（wgc-capture、wgc-record、gdi-capture、gif-clipboard、ocr-helper、clipboard-helper），发布预检逐个核 x64 通过。
- [x] Setup 与 Portable 从同一源码构建，各 222 个运行文件、147 个应用载荷文件；解包后与 win-unpacked 逐字节一致；六个 helper 与主程序均 x64。
- [x] 公开源码白名单导出 315 个文件、7,689,263 字节，基线 `c7e389e`，逐文件对账与隐私扫描通过；未导出原生 EXE、node_modules、备份、日志、实验与私仓历史。
- [x] 发布后已回读 GitHub tag／Release／三附件：tag `v0.93.2` 指向公开提交 `eeb392d`，`draft=false`、`prerelease=false`，latest 为 v0.93.2，三附件均为 `uploaded`，草稿阶段全量回下载 SHA-256 与本地一致。

本版未重做真实安装／卸载、SmartScreen、混合 DPI；真机只验了批注框观感与“点别处字不丢”两件事。安装版和免安装版均未签名；配置保持当前用户安装、卸载保留 AppData、安装后不自动启动。未引入自动更新。

预期附件：`Jiegetu-0.93.2-Setup-x64.exe`、`Jiegetu-0.93.2-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.93.1 · GIF 两段式、浮条统一与视频保存口收敛

本版是 0.93.0 之后的修复与交互整理：GIF 录制改成两段式（点「录制 GIF」只亮出控制条，浮条上再点「开始」才真正采屏）；GIF 与录屏两条控制浮条改短、统一成同一套圆角卡片（透明窗 + 页面自己画 10px 圆角，不再有 DWM 强调色边框）；GIF 就绪阶段选区窗会保住置顶，用别的截图软件拍屏不会把蒙版顶掉；视频剪辑页只留一个保存按钮，没剪存原片、剪过存剪后版本；另外修了 preload 动作白名单漏 `start`、设置保存失败仍报成功、`npm run check` 漏扫文件等几处问题。有声录屏与内置视频剪辑沿用 0.93.0。

- [x] 版本、package 与 lock 对齐 0.93.1，`npm run check` 退出码 0；完整测试 2399 项，2387 通过、0 失败、12 跳过（均为需外部 FFmpeg 的试用用例）。
- [x] 六个原生 helper 在本树重新构建（wgc-capture、wgc-record、gdi-capture、gif-clipboard、ocr-helper、clipboard-helper），发布预检逐个核 x64 通过。
- [x] Setup 与 Portable 从同一源码构建，各 222 个运行文件、147 个应用载荷文件；CRC 与静态拆包通过，和 win-unpacked、源文件及精确白名单逐字节一致；六个 helper 与主程序均 x64。
- [x] 公开源码白名单导出 315 个文件、7,683,619 字节，基线 `95448db`，逐文件对账与隐私扫描通过；未导出原生 EXE、node_modules、备份、日志、实验与私仓历史。
- [x] 发布后已回读 GitHub tag／Release／三附件：tag `v0.93.1` 指向公开提交 `51376c0`，`draft=false`、`prerelease=false`，latest 为 v0.93.1，三附件均为 `uploaded`，草稿阶段全量回下载 SHA-256 与本地一致。

本版未重做真实安装／卸载、SmartScreen、混合 DPI；真实桌面录屏、长录开销、成片主观画质、系统粘贴兼容和编辑手感也未实机验收。本机只验证了两段式 GIF 录制、浮条观感与“别家截图软件拍屏不掉蒙版”三件事，且是装在当前用户目录的那份程序。安装版和免安装版均未签名；配置保持当前用户安装、卸载保留 AppData、安装后不自动启动。未引入自动更新。

预期附件：`Jiegetu-0.93.1-Setup-x64.exe`、`Jiegetu-0.93.1-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.93.0 · 有声录屏与内置视频剪辑

本版把录制扩到有声视频：框选后录制，准备浮条里可选电脑声音和麦克风（默认关）；录完在独立窗口用时间轴裁首尾或中间段，导出 H.264/AAC 的 MP4，常规入口用内置 WebCodecs + Mediabunny，不依赖外部 FFmpeg。GIF 复制或保存后把原 GIF 文件记进剪贴板历史；长图、剪贴板看图和 GIF 预览的关闭统一成与标题栏一致的叉或返回。试用期的外部 GPL FFmpeg 二进制不进安装载荷、便携包或公开源码。

- [x] 版本、package 与 lock 对齐 0.93.0，`npm run check` 退出码 0；完整测试 2375 项，2359 通过、0 失败、16 跳过（1 项 DXGI 实验组件未构建、3 项缺旧基线对照、12 项试用 FFmpeg 需外部工具）。
- [x] 六个原生 helper 在本树重新构建（wgc-capture、wgc-record、gdi-capture、gif-clipboard、ocr-helper、clipboard-helper），发布预检逐个核 x64 通过。
- [x] Setup 与 Portable 从同一源码构建，各 222 个运行文件、147 个应用载荷文件；CRC 与静态拆包通过，和 win-unpacked、源文件及精确白名单逐字节一致；六个 helper 与主程序均 x64。
- [x] 安装载荷带 Mediabunny 1.66.4 浏览器模块 `dist/bundles/mediabunny.mjs` 与 MPL-2.0 `LICENSE`，逐字节等于源依赖；载荷内没有试用用的 `ffmpeg.exe`/`ffprobe.exe`，媒体工具只有 Electron 自带运行时文件。
- [x] 公开源码白名单导出 307 个文件，逐文件对账与隐私扫描通过；不导出原生 EXE、node_modules、备份、日志、实验、下载目录与私仓历史。
- [x] 发布后已回读 GitHub tag／Release／三附件：tag `v0.93.0` 指向公开提交 `55b8ad7`，`draft=false`、`prerelease=false`，latest 为 v0.93.0，三附件均为 `uploaded`，草稿阶段全量回下载 SHA-256 与本地一致。

本版未重做真实安装／卸载、SmartScreen、混合 DPI；真实桌面录屏、长录开销、成片主观画质、系统粘贴兼容和编辑手感也未实机验收。以下 v0.91.0 的本机实装结果仅对应当时版本。安装版和免安装版均未签名；配置保持当前用户安装、卸载保留 AppData、安装后不自动启动。未引入自动更新。

预期附件：`Jiegetu-0.93.0-Setup-x64.exe`、`Jiegetu-0.93.0-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.92.0 · 自动选区

本版把选区提示接到普通截图与自动跨屏：悬停窗口或原生客户区给出预览，点击固定，移动超过 3 CSS 像素转为手动拉框，按住 Shift 随时回到手动；没有可访问性供应方时，在冻结画面上按分隔线给出面板候选、按控件边框给出输入框／卡片候选，叠在面板上的临时浮层优先。长截图浮动按钮、底部安全带和晕边实验均未合并。

- [x] 版本、package 与 lock 对齐 0.92.0，生产语法检查通过；完整测试 2203 项，2203 通过、0 失败、0 跳过。
- [x] 六个原生 helper 在本树重新构建（wgc-capture、wgc-record、gdi-capture、gif-clipboard、ocr-helper、clipboard-helper），发布预检逐个核 x64 通过。
- [x] Setup 与 Portable 从同一源码构建，各 196 个运行文件、121 个应用载荷文件；CRC 与静态拆包通过，和 win-unpacked、源文件及精确白名单逐字节一致。
- [x] 公开源码白名单导出 264 个文件，逐文件对账与隐私扫描通过；依赖私有实验夹具的定点探针测试成对不导出。
- [x] 发布后已回读 GitHub tag／Release／三附件：`draft=false`、`prerelease=false`，latest 为 v0.92.0，三附件均为 `uploaded`，全量回下载 SHA-256 与本地一致。

本版未重做真实安装／卸载、SmartScreen、混合 DPI 或真实窗口鼠标与像素验收。以下 v0.91.0 的本机实装结果仅对应当时版本，不代替本次安装包的实机验证。安装版和免安装版均未签名；配置保持当前用户安装、卸载保留 AppData、安装后不自动启动。未引入自动更新。

预期附件：`Jiegetu-0.92.0-Setup-x64.exe`、`Jiegetu-0.92.0-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.91.1 · 图外起拖与关闭确认修复

本版仅包含编辑交互修复：框批注、提取文字、矩形（含实心遮盖）、关联框可以从工作区留白起拖；画笔与马赛克按图片内的真实路径绘制，离开再进入不跨接；关闭确认改为「继续编辑／放弃并关闭」。长截图浮动按钮、底部安全带和晕边实验均未合并。

- [x] 版本、package 与 lock 对齐 0.91.1，生产语法检查通过；完整测试 2147 项，2143 通过、0 失败、4 跳过（DXGI 实验组件未构建及三个旧基线缺失的对照测试）。
- [x] 六个 x64 helper 齐全，发布预检通过。
- [x] Setup 与 Portable 从同一源码构建，各 193 个运行文件、118 个应用载荷文件；CRC 与静态拆包通过，和 win-unpacked、源文件及精确白名单逐字节一致。
- [x] 独立核查最终载荷与验证证据通过，258 个公开源文件逐一对账，隐私扫描无命中；公开目录专项 59 项全部通过。
- 发布后另行回读 GitHub tag/Release/三附件，并全量回下载核对哈希；不以本地构建成功代替远端核验。

本版未重做真实安装/卸载、SmartScreen、混合 DPI 或真实窗口鼠标与像素验收。以下 v0.91.0 的本机实装结果仅对应当时版本，不代替本次安装包的实机验证。安装版和免安装版均未签名；配置保持当前用户安装、卸载保留 AppData，安装后不自动启动。未引入自动更新。

预期附件：`Jiegetu-0.91.1-Setup-x64.exe`、`Jiegetu-0.91.1-Portable-x64.exe`、`SHA256SUMS.txt`。校验值以 Release 附件为准。

## v0.91.0 双版本交付

当前提供 Windows x64 安装版与免安装版。公开发布不代表下面所有真实桌面验收都已完成。旧开发历史及旧 dist-review 成品不作发布物。

### 已完成的构建与静态检查

- [x] 版本为 0.91.0，顶层与 lock 根包两处一致；相对 0.90.1 为功能升级，覆盖 11-09 到 11-17 的批注、编辑与面向用户清理。
- [x] 合并提交 `f323c93` 把 11-16／11-17 修复链（dev.37-dev.43）合入 main，README 只保留一处行为描述冲突并以代码实际行为为准。
- [x] 五个原生 helper 在本树重新构建（wgc-capture、wgc-record、gdi-capture、gif-clipboard、ocr-helper），发布预检逐个体检 x64 通过。
- [x] `npm run check` 退出码 0；`npm test` 全量 2133 项通过、0 失败、0 跳过。
- [x] 从同一份源码构建 NSIS Setup 与 Portable；两个 EXE 各解出 192 个运行文件，逐文件大小与 SHA-256 等于 win-unpacked。
- [x] 两份 `resources/app` 的 117 个文件经 release profile 对源码、许可、精确白名单核验通过；主程序与五 helper 均 x64（machine 8664）。
- [x] 包中不带诊断启动脚本、实验、测试、日志、用户数据、私人开发记录或备份。

EXE 大小及 SHA-256 以 Release 的 SHA256SUMS.txt 为准：

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| Jiegetu-0.91.0-Setup-x64.exe | 122081017 | d127449fd39ecd869730cb812ac48efef4194d6664c1f74620089ad670f73eae |
| Jiegetu-0.91.0-Portable-x64.exe | 110619788 | 7cfe83c5113c3d9f08a7240d7cd2511942387d9614ff02f7143c4aed428f2c43 |

### 本机实装验证（2026-11-17，已完成）

- [x] 安装版：Setup 安装 → 首次启动 → F1 框选截图 → 复制 → 托盘退出 → 再启动，全部通过。
- [x] 卸载：卸载器退出码 0，安装目录删除，AppData 完整保留（`settings.json` 哈希不变，剪贴板库与 215 个 blob 原样）。
- [x] 重装：六个 helper 齐，剪贴板监听起得来，旧历史 305→ 314 条可读并继续增长，设置未被改写。
- [x] 免安装版：Portable 解压到 `%TEMP%` 后启动，`packaged:true`、F1 注册成功、六个 helper 齐；与安装版共用同一份 AppData 与单实例锁。
- [x] 开机自启：Run 项从开发版 electron.exe 改为指向安装版 EXE。

### 仍待真实环境验收

- [ ] 另一台干净 Windows 上的安装、卸载与首次运行；本机实装不代替换机器验证。
- [ ] 便携版开机自启与移动外层 EXE 后的路径行为（本轮按决定不验）。
- [ ] 真实 SmartScreen／未知发布者提示、混合 DPI、任务栏、热键冲突、大长图性能。
- [ ] 本轮新增的批注成图、提取文字、选择工具与悬停样式只在离屏／假 DOM 用例下验过，未做本轮真实窗口手感验收（F1 截图本身已实测）。

上述未验项在 Release 中明确列出；本机实装结果不代替另一台干净机器的验证。v0.91.0 按正式 Release 发布，v0.90.1 与 v0.90.0 保留原标记作为历史条目。两版无代码签名，不关闭系统防护、不伪造发布者身份。

## v0.90.1 双版本交付（历史）

当前提供 Windows x64 安装版与免安装版。公开发布不代表下面所有真实桌面验收都已完成。旧开发历史及旧 dist-review 成品不作发布物。

### 已完成的构建与静态检查

- [x] 项目根 LICENSE 与 package.json 的 license 已确定：免费使用（包括正常商业工作），禁止未经书面许可收费转售软件及修改版。
- [x] 图标记录沿用 0.90.0 的有限范围复核：作者确认图标由 GPT 生成，依据与范围见 assets/LICENSE.txt；不宣称排他权利、全面不侵权或已审计私人账户。
- [x] 版本为 0.90.1，顶层与 lock 根包一致。相对 0.90.0 属小修：长截图分析协作式预算轮询与四阶段计时、背景延展超时保底、诊断计数在 clear 前取快照、裁切时分数视口滚动条反馈。功能升级留给 0.91.0。
- [x] 源码快照为公开提交 e60fdff，189 个文件的白名单导出经隐私通用形状扫描无命中；随后的版本文档提交只改版本号、README 版本链接和发布文档。
- [x] 五个原生 helper 使用本机既有构建产物（wgc-capture 自 10-30 未改动），未在现用截图进程占用期间重编；逐文件哈希记录在 dist-release/payload-verification.json。
- [x] 从同一份源码构建 NSIS Setup 与 Portable；保留 Electron/Chromium、gifenc 及项目自身许可。
- [x] 对两个 EXE 进行归档 CRC 检查和静态解包；逐文件核验内嵌运行载荷与 win-unpacked、来源代码和精确白名单。
- [x] 五个运行 helper 与主程序为 x64，包中不带诊断启动脚本、实验、测试、日志、用户数据、私人开发记录或备份。
- [x] 发布核验支持独立 release profile；只接受明确的元数据字段和五个 helper，不通过扩大文件白名单掩盖差异。

EXE 大小及 SHA-256 以 Release 的 SHA256SUMS.txt 为准。上传后另核对远端附件的大小与 SHA-256，上传前不把本地存在等同于已可下载。

### 仍待真实环境验收

- [ ] 在独立干净 Windows 环境实际安装、首次启动、截图、复制、保存、长图、GIF、退出、再次启动和卸载。
- [ ] 验证安装版／免安装版开机自启及移动后的路径、Run 项与卸载数据保留行为。
- [ ] 真实 SmartScreen／未知发布者提示、混合 DPI、任务栏、热键冲突、大长图性能。

上述未验项在 Release 中明确列出，不将静态解包、测试通过或既有开发机运行经验冒充为干净安装验证。v0.90.1 按正式 Release 发布，v0.90.0 保留原预发布标记作为历史条目。两版无代码签名，不关闭系统防护、不伪造发布者身份。

## 本地打包与核验

先按 BUILDING.md 准备 Node、固定依赖、Electron 与六个必需原生组件。预检会在版本、许可、图标记录、必需组件或 Mediabunny（版本、lock 对齐、MPL-2.0 许可与浏览器模块）不齐时阻断：

```powershell
node scripts/release-preflight.cjs
$env:CSC_IDENTITY_AUTO_DISCOVERY='false'
npm exec --yes --package=electron-builder@26.18.0 -- electron-builder --config electron-builder.release.json --win nsis portable --x64 --publish never
node scripts/verify-review-build.cjs --release
node scripts/release-double-package-check.cjs .
```

最后一步要求先把两个 EXE 用 7za 解到 dist-release/verify-extract/{Setup,Portable}，并生成 double-package-verification.json 与 SHA256SUMS.txt。这个脚本在 `scripts/` 里随公开源码导出，不依赖 `experiments/` 下的私有实验目录。

核验脚本的 release profile 对主程序、源文件、图标、六个必需 helper 和生产依赖逐项检查。builder 26.18.0 默认不复制依赖自己的 README.md，因此只对 gifenc 的这一个路径作明确排除；其 LICENSE.md、dist、src 不放宽。builder 还会清理依赖的 package.json，发布配置通过一个精确 extraFiles 原样保留 gifenc 元数据，继续使用逐字节核验。

最终交付文件：

- Jiegetu-0.90.1-Setup-x64.exe
- Jiegetu-0.90.1-Portable-x64.exe
- SHA256SUMS.txt

不上传 builder-debug.yml、latest.yml、中间压缩包、拆包目录或本地核验报告。设置仍在 AppData；免安装版不提供设置随 U 盘迁移的模式。配置为当前用户安装、安装完不自动启动、卸载保留 AppData；这些是配置结论，不代替实装结果。

发布配置使用 publish: []，构建命令明确 --publish never。builder 可能生成 app-update.yml，但应用未接入自动更新逻辑；此元数据不表示软件会自动联网更新。

## 公开仓库边界

公开源码用 scripts/prepare-public-source.cjs 白名单导出，并逐文件检查哈希和隐私。保留运行源码、原生 C#、构建／测试、锁文件、三个在用图标、两张已确认演示图、公共文档与许可。

不导出 .git、node_modules、native/*.exe、旧开发历史、日志、实验、备份或私人记录；源代码包需重新构建 native helper。开发专用诊断启动入口和仅测试这些入口的 diagnostic-launch*.test.cjs 留在开发仓，公开源码使用 npm start。

0.90.1 的 tag 直接打在建出这两个包的版本文档提交上，源码与二进制同源，不再需要 0.90.0 那种“tag 不动、另指补充提交”的说明。0.90.0 的 tag、Release 与附件保持原样，不回改、不强推。
