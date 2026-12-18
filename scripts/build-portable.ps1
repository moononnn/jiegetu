# Build an independent Windows x64 trial. Never replace an existing nonempty package.
param(
  [string]$GoRoot = '',
  [string]$Gopath = '',
  [string]$RepoRoot = '',
  [string]$NativeDir = '',
  [string]$OutputDir = '',
  [string]$HuapanSource = '',
  [switch]$Trial
)

$ErrorActionPreference = 'Stop'
$worktree = Split-Path -Parent $PSScriptRoot
if (-not $RepoRoot) { $RepoRoot = $worktree }
$RepoRoot = [IO.Path]::GetFullPath($RepoRoot, $PWD.Path)
if (-not $NativeDir) { $NativeDir = Join-Path $RepoRoot 'native' }
if (-not $OutputDir) { $OutputDir = Join-Path $worktree 'dist-portable' }
$dist = [IO.Path]::GetFullPath($OutputDir, $PWD.Path)
$goapp = Join-Path $worktree 'goapp'
if (-not $GoRoot) {
  $goCmd = Get-Command go.exe -ErrorAction SilentlyContinue
  if ($goCmd) { $GoRoot = Split-Path -Parent $goCmd.Source }
}
if (-not $GoRoot) { throw '找不到 Go 工具链：把 go.exe 放进 PATH，或用 -GoRoot 指定它的目录。' }
if (-not $Gopath) { $Gopath = if ($env:GOPATH) { $env:GOPATH } else { Join-Path $env:USERPROFILE 'go' } }
$go = Join-Path $GoRoot 'go.exe'
$packageJson = Join-Path $RepoRoot 'package.json'
$appVersion = ([string](Get-Content -LiteralPath $packageJson -Raw | ConvertFrom-Json).version).Trim()
if (-not $appVersion) { throw "取不到版本号：$packageJson" }

if (Test-Path -LiteralPath $dist) {
  $existing = Get-Item -LiteralPath $dist -Force
  if (-not $existing.PSIsContainer -or ($existing.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
      @(Get-ChildItem -LiteralPath $dist -Force).Count -ne 0) {
    throw "不覆盖已存在的文件、链接或非空目录：$dist。请用 -OutputDir 指定新目录。"
  }
}

$helpers = @('wgc-capture.exe', 'gdi-capture.exe', 'clipboard-helper.exe', 'ocr-helper.exe', 'gif-clipboard.exe', 'cursor-tracker.exe')
$mediabunny = Join-Path $RepoRoot 'node_modules\mediabunny'
$copyDirs = @('renderer', 'core', 'assets') | ForEach-Object { Join-Path $RepoRoot $_ }
foreach ($dir in @($copyDirs) + @($mediabunny)) {
  $prefix = $dir.TrimEnd('\') + '\'
  if ($dist.Equals($dir, [StringComparison]::OrdinalIgnoreCase) -or $dist.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
    throw "输出目录不能放进源资源目录：$dist"
  }
}
# video-built-in-export.mjs imports this exact bundle.
$required = @($go, (Join-Path $goapp 'go.mod'),
  (Join-Path $RepoRoot 'renderer\index.html'), (Join-Path $RepoRoot 'renderer\video-built-in-export.mjs'),
  (Join-Path $mediabunny 'dist\bundles\mediabunny.mjs'), (Join-Path $mediabunny 'LICENSE'))
$required += $helpers | ForEach-Object { Join-Path $NativeDir $_ }
$missing = @($copyDirs | Where-Object { -not (Test-Path -LiteralPath $_ -PathType Container) })
if ($HuapanSource) {
  $HuapanSource = [IO.Path]::GetFullPath($HuapanSource, $PWD.Path)
  $wallMain = Join-Path $HuapanSource 'main.go'
  $required += @($wallMain, (Join-Path $HuapanSource 'go.mod'), (Join-Path $RepoRoot 'companion\huapan\config.json'))
  $paper = Join-Path $RepoRoot 'companion\huapan\paper'
  if (-not (Test-Path -LiteralPath $paper -PathType Container)) { $missing += $paper }
  if ((Test-Path -LiteralPath $wallMain -PathType Leaf) -and
      -not (Select-String -LiteralPath $wallMain -Pattern 'JIEGETU_HUAPAN_MANAGED' -Quiet -SimpleMatch)) {
    throw '便签墙源码没有支持独立配置的父子进程协议。'
  }
}
$missing += $required | Where-Object { -not (Test-Path -LiteralPath $_ -PathType Leaf) -or (Get-Item -LiteralPath $_).Length -eq 0 }
if ($missing.Count -gt 0) { throw "构建前检查未通过（缺少/空文件）：`n - $($missing -join "`n - ")" }

New-Item -ItemType Directory -Path $dist -Force | Out-Null
foreach ($dir in $copyDirs) { Copy-Item -LiteralPath $dir -Destination $dist -Recurse }
$nativeDst = New-Item -ItemType Directory -Path (Join-Path $dist 'native')
foreach ($exe in $helpers) { Copy-Item -LiteralPath (Join-Path $NativeDir $exe) -Destination $nativeDst.FullName }
# 旧的 GIF helper 不认识 --video，使用本树源码直接构建到候选目录。
& node -e 'require(process.argv[1]).build({ recording:true, recordingDir:process.argv[2] })' (Join-Path $PSScriptRoot 'build-capture.cjs') $nativeDst.FullName
if ($LASTEXITCODE -ne 0) { throw '原生选区录像组件构建失败' }
$modules = New-Item -ItemType Directory -Path (Join-Path $dist 'node_modules')
Copy-Item -LiteralPath $mediabunny -Destination $modules.FullName -Recurse

$readme = @"
截个图 · 免安装版

双击「截个图.exe」启动。
设置、剪贴板历史与日志存在 %APPDATA%\截个图，删掉这个文件夹不会动它们。
如果本机有旧版（0.97.x Electron 版）的设置与剪贴板历史，首次启动会复制一份过来，原件不动。
不要同时开两份截个图（安装版或另一个免安装拷贝）：会共用同一份设置、抢同一个截图热键。
"@
$ldflags = '-s -w -H=windowsgui'
# 检查更新把当前版本跟 GitHub 发布比，版本号从 package.json 取，跟安装器同源。
$ldflags += " -X main.appVersion=$appVersion"
if ($Trial) {
  $ldflags += ' -X main.trialBuild=isolated'
  $readme = @"
截个图 · 独立验收版

请先在日用版托盘正常退出，录制中或有未保存的图就先别切换。双击本文件夹的「截个图.exe」。
不迁入日用版设置和历史，不接管开机自启。默认 F1 截图，剪贴板记录默认关闭。
独立配置目录：%APPDATA%\Jiegetu-Go-Trial。默认保存到图片目录下的 Jiegetu-Go-Trial。
用完从试用版托盘退出，再用原桌面快捷方式打开日用版。关设置窗口只会收进托盘。
"@
  Set-Content -LiteralPath (Join-Path $dist 'trial-only') -Value 'isolated' -Encoding ascii
  Set-Content -LiteralPath (Join-Path $dist 'README-试用.txt') -Value $readme -Encoding utf8
} else {
  Set-Content -LiteralPath (Join-Path $dist '使用说明.txt') -Value $readme -Encoding utf8
}

# Publish the double-click entry only after all assets and the compiled program are ready.
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:GOPATH = $Gopath
if ($HuapanSource) {
  $wall = New-Item -ItemType Directory -Path (Join-Path $dist 'companion\huapan') -Force
  Copy-Item -LiteralPath (Join-Path $RepoRoot 'companion\huapan\config.json') -Destination $wall.FullName
  Copy-Item -LiteralPath $paper -Destination $wall.FullName -Recurse
  Push-Location $HuapanSource
  try {
    & $go build -trimpath -ldflags '-s -w -H=windowsgui' -o (Join-Path $wall.FullName 'huapan.exe') .
    if ($LASTEXITCODE -ne 0) { throw "便签墙构建失败：$LASTEXITCODE" }
  } finally {
    Pop-Location
  }
  Set-Content -LiteralPath (Join-Path $wall.FullName 'managed-profile-v1') -Value 'managed-profile-v1' -Encoding utf8
}
$exePath = Join-Path $dist '截个图.exe'
$pending = Join-Path $dist 'build-incomplete.tmp'
Push-Location $goapp
try {
  & $go build -trimpath -ldflags $ldflags -o $pending .
  if ($LASTEXITCODE -ne 0) { throw "go build 失败：$LASTEXITCODE。目录未发布可执行入口，请换新目录重试。" }
  Move-Item -LiteralPath $pending -Destination $exePath
} finally {
  Pop-Location
}
Get-Item -LiteralPath $exePath | Select-Object FullName, Length, LastWriteTime
