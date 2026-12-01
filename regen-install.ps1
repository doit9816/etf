# regen-install.sh 单独重新生成 mac/Linux 一键安装脚本
Set-Location $PSScriptRoot
$Tar = "$env:SystemRoot\System32\tar.exe"
$Hdr = Join-Path $PSScriptRoot "build\install-header.sh"
$hdrRaw = [IO.File]::ReadAllText($Hdr, [Text.UTF8Encoding]::new($false))
foreach ($t in @(@{os="darwin";arch="arm64"},@{os="darwin";arch="amd64"},@{os="linux";arch="amd64"},@{os="linux";arch="arm64"})) {
    $altArch = @{ "amd64" = "x86_64"; "arm64" = "aarch64" }[$t.arch]
    $name = "etf-$($t.os)-$($t.arch)"
    $hdr = $hdrRaw.Replace("__OS__", $t.os).Replace("__ARCH__", $altArch).Replace("`r`n", "`n")
    $hdrBytes = [Text.UTF8Encoding]::new($false).GetBytes($hdr)
    $payload = Join-Path $env:TEMP "etf-payload-$name.tgz"
    $files = @("etf","etfnet-core","etfnet-cli")
    if (Test-Path (Join-Path $PSScriptRoot "dist\pkg\$name\etf-gui")) { $files += "etf-gui" }
    & $Tar -czf $payload -C (Join-Path $PSScriptRoot "dist\pkg\$name") @files
    if ($LASTEXITCODE -ne 0) { throw "payload 失败: $name" }
    $out = Join-Path $PSScriptRoot "dist\$name-install.sh"
    $pl = [IO.File]::ReadAllBytes($payload)
    $fs = [IO.File]::Create($out)
    $fs.Write($hdrBytes,0,$hdrBytes.Length)
    $fs.Write($pl,0,$pl.Length)
    $fs.Close()
    Remove-Item $payload -Force
    Write-Host "OK $name-install.sh ($([math]::Round((Get-Item $out).Length/1MB,1)) MB) payload=$($files -join '+')"
}
