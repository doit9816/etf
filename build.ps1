# build.ps1 - etf 一键打包脚本（Windows 上运行）
# 功能：混淆编译 CLI + GUI（Windows），交叉编译 macOS/Linux CLI，
#       自动组装 dist/pkg 五平台目录，打 zip 包
# 用法：powershell -File build.ps1            # 全量打包
#       powershell -File build.ps1 -SkipObf   # 跳过混淆（快速调试用普通 go build）
param(
    [switch]$SkipObf,
    [string]$Version = "1.0.44"   # 语义化版本号（x.y.z），用于更新检测；正式发布由 CI 注入 tag 版本
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

# ---- 环境（C 盘空间不足时重定向到 H 盘） ----
$env:GOTOOLCHAIN = "go1.23.12"   # garble 兼容版本
$env:GOTMPDIR    = "H:\tmpbuild"
$env:GOCACHE     = "H:\tmpbuild\gocache"   # 构建缓存也放 H 盘，避免 C 盘写满
$env:TMP         = "H:\tmpbuild"
$env:TEMP        = "H:\tmpbuild"
if (-not (Test-Path "H:\tmpbuild\gocache")) { New-Item -ItemType Directory -Path "H:\tmpbuild\gocache" -Force | Out-Null }

$env:PATH = "$(go env GOPATH)\bin;$env:PATH"  # garble 所在目录
if (-not (Get-Command garble -ErrorAction SilentlyContinue)) { throw "未找到 garble，请先: go install mvdan.cc/garble@v0.12.0" }
# 只混淆本项目包；walk/win 依赖反射建窗口，全量混淆会 panic（双击打不开）
$env:GOGARBLE = "etf,etf/..."

$PkgRoot = "dist\pkg"
$Dist    = "dist"

# 平台列表：GOOS/GOARCH
$Targets = @(
    @{os="windows"; arch="amd64"},
    @{os="darwin";  arch="arm64"},
    @{os="darwin";  arch="amd64"},
    @{os="linux";   arch="amd64"},
    @{os="linux";   arch="arm64"}
)

function Build-Gui($out) {
    # GUI（./gui 包）：-H windowsgui 隐藏控制台窗口
    $env:GOOS = "windows"; $env:GOARCH = "amd64"
    if ($SkipObf) {
        go build -trimpath -ldflags "-s -w -H windowsgui -X etf/core.AppVersion=$Version" -o $out ./gui
    } else {
        cmd /c "garble -literals -tiny -seed=random build -trimpath -ldflags ""-s -w -H windowsgui -X etf/core.AppVersion=$Version"" -o $out ./gui 2>&1"
    }
    if ($LASTEXITCODE -ne 0) { throw "编译失败: GUI -> $out" }
    # 断言是 Windows GUI 子系统(2)。若为 3(控制台)，运行时会拖着一个黑窗口
    $full = [IO.Path]::GetFullPath($out)
    $fs = [IO.File]::OpenRead($full); $br = New-Object IO.BinaryReader($fs)
    $fs.Position = 0x3C; $peOff = $br.ReadInt32(); $fs.Position = $peOff + 0x5C
    $sub = $br.ReadUInt16(); $br.Close()
    if ($sub -ne 2) { throw "GUI 子系统错误(Subsystem=$sub)，应为 2(GUI)，否则运行时会带黑窗口: $out" }
    Write-Host "  [OK] $out  (GUI 子系统)"
}

function Build-Cli($os, $arch, $out) {
    $env:GOOS = $os; $env:GOARCH = $arch
    if ($os -eq "windows") {
        # CLI（根包 .）：保留控制台子系统以便输出日志
        if ($SkipObf) {
            go build -trimpath -ldflags "-s -w -X etf/core.AppVersion=$Version" -o $out .
        } else {
            cmd /c "garble -literals -tiny -seed=random build -trimpath -ldflags ""-s -w -X etf/core.AppVersion=$Version"" -o $out . 2>&1"
        }
    } else {
        # 交叉编译：无 cgo，走 core/dll_other.go 存根（目标机需 dylib/so）
        $env:CGO_ENABLED = "0"
        if ($SkipObf) {
            go build -trimpath -ldflags "-s -w -X etf/core.AppVersion=$Version" -o $out .
        } else {
            cmd /c "garble -literals -tiny -seed=random build -trimpath -ldflags ""-s -w -X etf/core.AppVersion=$Version"" -o $out . 2>&1"
        }
        Remove-Item Env:CGO_ENABLED
    }
    if ($LASTEXITCODE -ne 0) { throw "编译失败: $os/$arch -> $out" }
    Write-Host "  [OK] $out"
}

Write-Host "==> 1/5 混淆编译 Windows 版（CLI + GUI）"
Build-Gui "etf-gui.exe"
Build-Cli windows amd64 "etf.exe"

Write-Host "==> 2/5 交叉编译 macOS / Linux CLI"
foreach ($t in ($Targets | Where-Object { $_.os -ne "windows" })) {
    $name = "etf-$($t.os)-$($t.arch)"
    if ($t.os -eq "windows") { $name += ".exe" }
    Build-Cli $t.os $t.arch $name
}

Write-Host "==> 3/5 组装 dist/pkg 各平台目录"
foreach ($t in $Targets) {
    $dir = Join-Path $PkgRoot "etf-$($t.os)-$($t.arch)"
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    # 包内只用 ASCII 文件名 README.txt（zip 中文文件名跨平台乱码），中文说明保留在 dist 根目录
    Copy-Item "dist\使用说明.txt" (Join-Path $dir "README.txt") -Force
    if ($t.os -eq "windows") {
        # 内核 DLL 优先取工程根目录，没有则取 third_party（CI 与干净 clone 用）
        $dllDir = if (Test-Path "etfnet.dll") { "." } else { "third_party\windows" }
        Copy-Item "etf-gui.exe","etf.exe" $dir -Force
        Copy-Item (Join-Path $dllDir "etfnet.dll"),(Join-Path $dllDir "wintun.dll") $dir -Force
    } else {
        $bin = Join-Path $dir "etf"
        if (Test-Path $bin) { [IO.File]::Delete($bin) }
        # 优先使用真实机器上编译的原生二进制（含 cgo，Mac 网络核心直连能力更强）
        $native = Join-Path $PSScriptRoot "build\mac-native\etf-$($t.os)-$($t.arch)\etf"
        if (Test-Path $native) {
            Copy-Item $native $bin -Force
            Write-Host "    (使用原生编译版: $native)"
        } else {
            Copy-Item "etf-$($t.os)-$($t.arch)" $bin -Force
        }
        Remove-Item "etf-$($t.os)-$($t.arch)" -Force
        # 原生编译的 GUI（有则打入包）
        $nativeGui = Join-Path $PSScriptRoot "build\mac-native\etf-$($t.os)-$($t.arch)\etf-gui"
        if (Test-Path $nativeGui) { Copy-Item $nativeGui (Join-Path $dir "etf-gui") -Force }
        # 内置网络核心（官方预编译，中性命名）
        $altArch = @{ "amd64" = "x86_64"; "arm64" = "aarch64" }[$t.arch]
        $altOs   = @{ "darwin" = "macos"; "linux" = "linux" }[$t.os]
        $coreDir = "build\core264\easytier-$altOs-$altArch"
        Copy-Item "$coreDir\etfnet-core","$coreDir\etfnet-cli" $dir -Force
        # 跨平台 GUI 源码（目标机有 Go 即可构建: src/build.sh）
        $src = Join-Path $dir "src"
        New-Item -ItemType Directory -Force -Path (Join-Path $src "core"), (Join-Path $src "gui-fyne") | Out-Null
        Copy-Item "go.mod","go.sum" $src -Force
        Copy-Item "$PSScriptRoot\packaging\src-build.sh" (Join-Path $src "build.sh") -Force
        Copy-Item "gui-fyne\*.go" (Join-Path $src "gui-fyne") -Force
        Copy-Item "core\*.go" (Join-Path $src "core") -Force
        Copy-Item "core\desktop" (Join-Path $src "core") -Recurse -Force
    }
    Write-Host "  [OK] $($dir.Replace('$PSScriptRoot\',''))"
}

Write-Host "==> 4/5 打 zip 包"
$Tar = "$env:SystemRoot\System32\tar.exe"
Push-Location $Dist
foreach ($t in $Targets) {
    $name = "etf-$($t.os)-$($t.arch)"
    # bsdtar --format zip：正斜杠路径、UTF-8 文件名；先出临时文件再覆盖（沙箱不允许直接删除/覆盖写）
    $tmpZip = Join-Path $env:TEMP "$name.zip"
    if (Test-Path $tmpZip) { [IO.File]::Delete($tmpZip) }
    & $Tar --format zip -cf $tmpZip -C (Join-Path $PSScriptRoot "$PkgRoot\$name") .
    if ($LASTEXITCODE -ne 0) { throw "zip 失败: $name" }
    Copy-Item $tmpZip "$name.zip" -Force
    Remove-Item $tmpZip -Force
    Write-Host "  [OK] $name.zip ($([math]::Round((Get-Item "$name.zip").Length/1MB,1)) MB)"
}
Pop-Location

# ---- mac/Linux 一键安装脚本（自解压：sudo bash xxx-install.sh） ----
$Tar = "$env:SystemRoot\System32\tar.exe"
$Hdr = Join-Path $PSScriptRoot "packaging\install-header.sh"
if ((Test-Path $Tar) -and (Test-Path $Hdr)) {
    Write-Host "==> 4.5/6 生成 mac/Linux 一键安装脚本"
    $hdrRaw = [IO.File]::ReadAllText($Hdr, [Text.UTF8Encoding]::new($false))
    foreach ($t in ($Targets | Where-Object { $_.os -ne "windows" })) {
        $altArch = @{ "amd64" = "x86_64"; "arm64" = "aarch64" }[$t.arch]
        $name = "etf-$($t.os)-$($t.arch)"
        $hdr = $hdrRaw.Replace("__OS__", $t.os).Replace("__ARCH__", $altArch).Replace("`r`n", "`n")
        $hdrBytes = [Text.UTF8Encoding]::new($false).GetBytes($hdr)
        $payload = Join-Path $env:TEMP "etf-payload-$name.tgz"
        $payloadFiles = @("etf", "etfnet-core", "etfnet-cli")
        if (Test-Path (Join-Path $PSScriptRoot "$PkgRoot\$name\etf-gui")) { $payloadFiles += "etf-gui" }
        & $Tar -czf $payload -C (Join-Path $PSScriptRoot "$PkgRoot\$name") @payloadFiles
        if ($LASTEXITCODE -ne 0) { throw "payload 打包失败: $name" }
        $out = Join-Path $Dist "$name-install.sh"
        $pl = [IO.File]::ReadAllBytes($payload)
        $fs = [IO.File]::Create($out)
        $fs.Write($hdrBytes, 0, $hdrBytes.Length)
        $fs.Write($pl, 0, $pl.Length)
        $fs.Close()
        Remove-Item $payload -Force
        Write-Host "  [OK] $out"
    }
}

# ---- 一键安装包（NSIS，本机无 NSIS 时跳过） ----
$Ns = "C:\Program Files (x86)\NSIS\makensis.exe"
if (Test-Path $Ns) {
    Write-Host "==> 5/6 打一键安装包（NSIS）"
    & $Ns installer.nsi | Select-Object -Last 1
    if ($LASTEXITCODE -ne 0) { Write-Warning "NSIS 安装包编译失败，zip 包不受影响" }
} else {
    Write-Host "==> 5/6 跳过一键安装包（未安装 NSIS）"
}

Write-Host "==> 6/6 完成"
Write-Host "产物："
Get-ChildItem $Dist -File | Format-Table Name, @{L="大小(MB)";E={[math]::Round($_.Length/1MB,1)}} -AutoSize
Write-Host "提示：macOS/Linux 版需在对应系统上用 build-mac.sh / cargo 编译 dylib/so 后配套发布。"
