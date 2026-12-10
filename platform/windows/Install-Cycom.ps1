<#
 One-line installer/updater for the cycom CLI on Windows (re-run to update):
   irm https://raw.githubusercontent.com/Cytech-Team/CyComAgent-MCP/main/platform/windows/Install-Cycom.ps1 | iex
 Verifies SHA-256 against the release's SHA256SUMS-sync. No admin rights needed.
#>
$ErrorActionPreference = 'Stop'
$repo    = if ($env:CYCOM_UPSTREAM_REPO) { $env:CYCOM_UPSTREAM_REPO } else { 'Cytech-Team/CyComAgent-MCP' }
$channel = if ($env:CYCOM_RELEASE_CHANNEL) { $env:CYCOM_RELEASE_CHANNEL } else { 'prerelease' }
$asset   = 'cycom-windows-amd64.exe'
$destDir = if ($env:CYCOM_INSTALL_DIR) { $env:CYCOM_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'CyCom\bin' }
$dest    = Join-Path $destDir 'cycom.exe'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
New-Item -ItemType Directory -Force -Path $destDir | Out-Null

$wantPre = ($channel -ne 'stable')
$releases = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases?per_page=100" -Headers @{ Accept = 'application/vnd.github+json' }
$done = $false
foreach ($r in ($releases | Where-Object { [bool]$_.prerelease -eq $wantPre })) {
    $base = "https://github.com/$repo/releases/download/$($r.tag_name)"
    try { $sums = (Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS-sync").Content } catch { continue }
    $line = ($sums -split "`n") | Where-Object { $_ -match "\s\*?$([regex]::Escape($asset))\s*$" } | Select-Object -First 1
    if (-not $line) { continue }
    $want = ($line.Trim() -split '\s+')[0].ToLower()
    $tmp = Join-Path $env:TEMP "cycom-$([guid]::NewGuid()).exe"
    try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $tmp } catch { continue }
    if ((Get-FileHash -Algorithm SHA256 -Path $tmp).Hash.ToLower() -ne $want) {
        Write-Warning "checksum mismatch in $($r.tag_name); trying older release"; Remove-Item $tmp -Force; continue
    }
    Move-Item -Force $tmp $dest
    Write-Host "installed cycom $($r.tag_name) -> $dest"
    $done = $true; break
}
if (-not $done) {
    if (Get-Command go -ErrorAction SilentlyContinue) {
        Write-Host 'no release asset found; building from source with go install...'
        $env:GOBIN = $destDir; $env:CGO_ENABLED = '0'
        go install "github.com/$repo/cmd/cycom@main"
    } else { throw "No release contains $asset yet and Go is not installed." }
}
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $destDir) {
    [Environment]::SetEnvironmentVariable('Path', "$userPath;$destDir", 'User')
    Write-Host "added $destDir to your PATH (open a new terminal)"
}
& $dest version
Write-Host 'next: cycom doctor'
