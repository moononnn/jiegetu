# 第三方组件与素材说明

本文件不替代项目自身的 LICENSE，也不为未确认来源的图标授予许可。公开发布前须完成素材授权和最终二进制内声明核验。

## gifenc 1.0.3

用途：GIF 编码（0.98.0 起运行包不再使用；保留原文供 0.97.x 及更早版本追溯）。上游：https://github.com/mattdesl/gifenc 。许可：MIT。来源：锁定依赖中的 `node_modules/gifenc/LICENSE.md`，原文如下。生产包须保留该文件。

```text
The MIT License (MIT)
Copyright (c) 2017 Matt DesLauriers

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND,
EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.
IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM,
DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE
OR OTHER DEALINGS IN THE SOFTWARE.
```

## Mediabunny 1.66.4

用途：本地视频剪辑的解封装与封装。许可：MPL-2.0，生产包需保留该组件的 `LICENSE`。使用未修改的 npm 浏览器模块。对应源码：https://github.com/Vanilagy/mediabunny/tree/2953e86300eb0b086a7e7e4aeaa0d9afd345339e ，其源码以 MPL-2.0 提供。发布前核对安装载荷里的许可文件、声明和可访问的对应源码。

## 0.98.0 起运行包的变化

0.98.0 的运行内核从 Electron 换成了 Go（界面用系统自带的 WebView2）。Electron 44.9.2 与 gifenc 1.0.3 不再进入安装包或免安装包（上文保留它们的许可原文，供 0.97.x 及更早版本追溯）。GIF 编解码现在由 Go 标准库完成；运行包仍随附 Mediabunny 1.66.4 的浏览器模块与 MPL-2.0 许可（见上）。

## Go 二进制内链接的第三方模块

以下清单按 0.98.0 成品 `截个图.exe` 的 `go version -m` 实际链接的模块列出；许可证名称按各模块缓存中的 LICENSE 文件核对。

| 模块 | 版本 | 用途 | 许可 |
| --- | --- | --- | --- |
| github.com/egoist/mygo | v0.10.0 | Windows 原生窗口、托盘、WebView2 壳 | MIT |
| github.com/ebitengine/purego | v0.11.1 | 动态调用系统 DLL（mygo 依赖） | Apache-2.0 |
| github.com/go-text/typesetting | v0.3.5 | 文字排版（mygo 文本测量） | Unlicense / BSD-3-Clause 双许可 |
| github.com/dustin/go-humanize | v1.1.0 | 体积等格式化 | MIT |
| github.com/mattn/go-isatty | v0.0.24 | 终端检测（间接依赖） | MIT |
| github.com/ncruces/go-strftime | v1.1.0 | 时间格式化（间接依赖） | MIT |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | 大整数 FFT（间接依赖） | BSD-3-Clause |
| golang.org/x/image | v0.46.0 | 图像处理 | BSD-3-Clause |
| golang.org/x/net | v0.59.0 | 网络补充 | BSD-3-Clause |
| golang.org/x/sys | v0.50.0 | Windows 系统调用 | BSD-3-Clause |
| golang.org/x/text | v0.43.0 | 文本编码与排版 | BSD-3-Clause |
| modernc.org/sqlite | v1.64.0 | 纯 Go SQLite（剪贴板历史库） | BSD-3-Clause（SQLite 本身为公有领域；见其 LICENSE、LICENSE-SQLITE、LICENSE-3RD-PARTY.md） |
| modernc.org/libc | v1.80.1 | 纯 Go libc（modernc sqlite 依赖） | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | 数学工具（间接依赖） | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | 内存分配（间接依赖） | BSD-3-Clause |

Go 标准库编译进二进制的部分按 Go 的 BSD-3-Clause 许可（含其 PATENTS 授权）。各模块完整许可原文随 Go 模块缓存与上游仓库提供；本表为 0.98.0 发布时的核对结果。

## 构建工具

构建与测试使用的开发依赖以 `package-lock.json` 为准；electron-builder 等只用于 0.97.x 及更早版本。运行包不含开发依赖目录；NSIS 安装器外壳使用本机 NSIS 3 编译，其许可不因编译产物而改变。
## 在用图标

`assets/app-icon.png`、`assets/app-icon.ico`、`assets/tray-scroll.png` 由作者 moononnn 使用 GPT 生成。2026-11-03 已按作者来源声明，对照 OpenAI 公开条款全文复核随软件分发依据；来源、条款原文节选与核查范围见随包 `assets/LICENSE.txt`。它们是 AI 生成素材，不描述为手绘或排他版权素材，也不表示 OpenAI 背书。未使用的 `assets/tray-girl.png` 不进入公开源码或运行包。
