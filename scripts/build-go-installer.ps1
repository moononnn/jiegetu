# 编译「截个图」安装器。
#
# 只做编译：从 -SourceDir 指定的已验便携包取固定清单里的资源，
# 复制到独立工作目录，再用 makensis
# 编译 build\go-installer.nsi。不实机安装、不卸载、不替换任何现用文件、不进交付区。
#
# 用法：
#   pwsh -File scripts\build-go-installer.ps1 -SourceDir 'D:\path\to\verified-portable'
param(
  [string]$SourceDir = '',
  [string]$OutputDir = '',
  [string]$Version = '',
  [string]$Makensis = '',
  [string]$GoRoot = ''
)

$ErrorActionPreference = 'Stop'
$repoRoot = [IO.Path]::GetFullPath((Split-Path -Parent $PSScriptRoot), $PWD.Path)
$buildDir = Join-Path $repoRoot 'build'
$nsi = Join-Path $buildDir 'go-installer.nsi'

if (-not (Test-Path -LiteralPath $nsi -PathType Leaf)) { throw "找不到安装器脚本：$nsi" }

if (-not $SourceDir) { throw '必须用 -SourceDir 指定已验证的新便携构建，不默认拿桌面测试版。' }
$SourceDir = [IO.Path]::GetFullPath($SourceDir, $PWD.Path)
if (-not $OutputDir) { $OutputDir = Join-Path $repoRoot ('_backups\go-installer-' + (Get-Date -Format 'yyyyMMdd-HHmmss')) }
$OutputDir = [IO.Path]::GetFullPath($OutputDir, $PWD.Path)

if (-not $Version) {
  $pkg = Get-Content -LiteralPath (Join-Path $repoRoot 'package.json') -Raw | ConvertFrom-Json
  if ($pkg.version) { $Version = [string]$pkg.version }
}
if ($Version -notmatch '^\d+\.\d+\.\d+(-[A-Za-z0-9.-]+)?$') { throw '安装候选版本号无效。' }

# --- 找 makensis（需要 MUI2 与 nsDialogs 插件）------------------------------
if (-not $Makensis) {
  $cache = Join-Path $env:LOCALAPPDATA 'electron-builder\Cache\nsis-3.0.4.1'
  $candidates = @(Get-ChildItem -Path $cache -Recurse -Filter makensis.exe -File -ErrorAction SilentlyContinue)
  foreach ($c in $candidates) {
    $dir = $c.DirectoryName
    $nsisDir = if ((Split-Path $dir -Leaf) -eq 'Bin') { Split-Path $dir -Parent } else { $dir }
    $ok = (Test-Path -LiteralPath (Join-Path $nsisDir 'Include\MUI2.nsh') -PathType Leaf) -and
          (Test-Path -LiteralPath (Join-Path $nsisDir 'Include\nsDialogs.nsh') -PathType Leaf) -and
          (Test-Path -LiteralPath (Join-Path $nsisDir 'Contrib\Modern UI 2\MUI2.nsh') -PathType Leaf) -and
          (Test-Path -LiteralPath (Join-Path $nsisDir 'Plugins\x86-unicode\nsDialogs.dll') -PathType Leaf)
    if ($ok) { $Makensis = $c.FullName; $NsisDir = $nsisDir; break }
  }
  if (-not $Makensis) { throw "没找到可用的 makensis（需要 Include\MUI2.nsh 与 Plugins\x86-unicode\nsDialogs.dll）：$cache" }
} else {
  $Makensis = [IO.Path]::GetFullPath($Makensis, $PWD.Path)
  $dir = Split-Path $Makensis -Parent
  $NsisDir = if ((Split-Path $dir -Leaf) -eq 'Bin') { Split-Path $dir -Parent } else { $dir }
}
Write-Host "makensis: $Makensis"

# --- 校验便携包：只读固定清单，绝不整仓 glob ------------------------------
if (-not (Test-Path -LiteralPath $SourceDir -PathType Container)) {
  throw "便携包目录不存在：$SourceDir（用 -SourceDir 指定已验便携包的绝对路径）"
}
if (Test-Path -LiteralPath (Join-Path $SourceDir 'trial-only')) { throw '独立验收版禁止转成安装包。' }
$helpers = @('wgc-capture.exe', 'wgc-record.exe', 'gdi-capture.exe', 'clipboard-helper.exe', 'ocr-helper.exe', 'gif-clipboard.exe', 'cursor-tracker.exe')
$requiredFiles = @(
  (Join-Path $SourceDir '截个图.exe'),
  (Join-Path $SourceDir 'renderer\index.html'),
  (Join-Path $SourceDir 'node_modules\mediabunny\dist\bundles\mediabunny.mjs'),
  (Join-Path $SourceDir 'node_modules\mediabunny\LICENSE'),
  (Join-Path $SourceDir 'companion\huapan\huapan.exe'),
  (Join-Path $SourceDir 'companion\huapan\managed-profile-v1'),
  (Join-Path $SourceDir 'companion\huapan\config.json')
)
$requiredFiles += $helpers | ForEach-Object { Join-Path $SourceDir "native\$_" }
$requiredDirs = @('renderer', 'core', 'assets', 'native', 'node_modules\mediabunny', 'companion\huapan\paper')

$missing = @($requiredFiles | Where-Object { -not (Test-Path -LiteralPath $_ -PathType Leaf) -or (Get-Item -LiteralPath $_).Length -eq 0 })
$missing += @($requiredDirs | Where-Object { -not (Test-Path -LiteralPath (Join-Path $SourceDir $_) -PathType Container) })
if ($missing.Count -gt 0) {
  throw "便携包检查未通过（缺少/空文件）：`n - $($missing -join "`n - ")"
}
$exeItem = Get-Item -LiteralPath (Join-Path $SourceDir '截个图.exe')
Write-Host ("便携包：{0}  ({1:N0} bytes 截个图.exe)" -f $SourceDir, $exeItem.Length)

# --- staging：只建自己的目录，不覆盖现成非空目录 --------------------------
$sourcePrefix = $SourceDir.TrimEnd('\') + '\'
$outputPrefix = $OutputDir.TrimEnd('\') + '\'
if ($OutputDir.Equals($SourceDir, [StringComparison]::OrdinalIgnoreCase) -or
    $OutputDir.StartsWith($sourcePrefix, [StringComparison]::OrdinalIgnoreCase) -or
    $SourceDir.StartsWith($outputPrefix, [StringComparison]::OrdinalIgnoreCase)) {
  throw "staging 不能放进便携包、也不能被便携包包含：$OutputDir"
}

if (Test-Path -LiteralPath $OutputDir) {
  $existing = Get-Item -LiteralPath $OutputDir -Force
  if (-not $existing.PSIsContainer -or ($existing.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
      @(Get-ChildItem -LiteralPath $OutputDir -Force).Count -ne 0) {
    throw "staging 不能覆盖文件、链接或非空目录：$OutputDir"
  }
}

$stageSource = Join-Path $OutputDir 'source'
$outExe = Join-Path $OutputDir ("Jiegetu-{0}-Setup-x64.exe" -f $Version)
New-Item -ItemType Directory -Path $stageSource -Force | Out-Null

# --- 复制固定清单 --------------------------------------------------------
Copy-Item -LiteralPath (Join-Path $SourceDir '截个图.exe') -Destination $stageSource
foreach ($d in @('renderer', 'core', 'assets')) {
  Copy-Item -LiteralPath (Join-Path $SourceDir $d) -Destination $stageSource -Recurse
}
$nativeDst = New-Item -ItemType Directory -Path (Join-Path $stageSource 'native') -Force
foreach ($h in $helpers) { Copy-Item -LiteralPath (Join-Path $SourceDir "native\$h") -Destination $nativeDst.FullName }
$modulesDst = New-Item -ItemType Directory -Path (Join-Path $stageSource 'node_modules') -Force
Copy-Item -LiteralPath (Join-Path $SourceDir 'node_modules\mediabunny') -Destination $modulesDst.FullName -Recurse
$wallSrc = Join-Path $SourceDir 'companion\huapan'
$wallDst = New-Item -ItemType Directory -Path (Join-Path $stageSource 'companion\huapan') -Force
foreach ($name in @('huapan.exe', 'managed-profile-v1', 'config.json', 'paper')) {
  Copy-Item -LiteralPath (Join-Path $wallSrc $name) -Destination $wallDst.FullName -Recurse
}

# 安装记号：与 Go installedWelcomeAt 的契约完全一致（ASCII + CRLF）。
$markerText = "jiegetu-go-installed-v1`r`n"
$markerPath = Join-Path $stageSource 'jiegetu-go.installed'
[IO.File]::WriteAllBytes($markerPath, [Text.Encoding]::ASCII.GetBytes($markerText))
$markerBytes = [IO.File]::ReadAllBytes($markerPath)
if ($markerBytes.Length -ne 25 -or [Text.Encoding]::ASCII.GetString($markerBytes) -ne $markerText) {
  throw "安装记号写入校验失败：$markerPath"
}

# 校验器和清单只进入安装器临时目录，不混入待安装载荷。
$manifest = Join-Path $OutputDir 'payload.json'
$verifier = Join-Path $OutputDir 'verifysetup.exe'
$entries = @(Get-ChildItem -LiteralPath $stageSource -File -Recurse -Force | Sort-Object FullName | ForEach-Object {
  if ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "载荷包含链接：$($_.FullName)" }
  [ordered]@{ path = [IO.Path]::GetRelativePath($stageSource, $_.FullName).Replace('\', '/'); sha256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant() }
})
[IO.File]::WriteAllText($manifest, (ConvertTo-Json -InputObject $entries -Compress), [Text.UTF8Encoding]::new($false))
$manifestHash = (Get-FileHash -LiteralPath $manifest -Algorithm SHA256).Hash.ToLowerInvariant()
if (-not $GoRoot) {
  $goCmd = Get-Command go.exe -ErrorAction SilentlyContinue
  if ($goCmd) { $GoRoot = Split-Path -Parent $goCmd.Source }
}
if (-not $GoRoot) { throw '找不到 Go 工具链：把 go.exe 放进 PATH，或用 -GoRoot 指定它的目录。' }
$go = Join-Path $GoRoot 'go.exe'
Push-Location (Join-Path $repoRoot 'goapp')
try {
  & $go build -trimpath -ldflags '-s -w -H=windowsgui' -o $verifier ./cmd/verifysetup
  if ($LASTEXITCODE -ne 0) { throw '安装校验器编译失败' }
} finally { Pop-Location }

# --- 编译 ---------------------------------------------------------------
$mkArgs = @('/WX', "/DSTAGE=$stageSource", "/DVERSION=$Version", "/DOUTFILE=$outExe", "/DVERIFYEXE=$verifier", "/DPAYLOAD=$manifest", "/DPAYLOADHASH=$manifestHash", $nsi)
Write-Host "编译：makensis $nsi"
& $Makensis @mkArgs
if ($LASTEXITCODE -ne 0) { throw "makensis 失败：$LASTEXITCODE" }
if (-not (Test-Path -LiteralPath $outExe -PathType Leaf)) { throw "编译结束但没找到输出：$outExe" }

Get-Item -LiteralPath $outExe | Select-Object FullName, Length, LastWriteTime
