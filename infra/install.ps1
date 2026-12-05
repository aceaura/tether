# tether installer for Windows (no admin required). Works on Windows PowerShell 5.1 and pwsh 7.
#   irm https://raw.githubusercontent.com/aceaura/tether/main/infra/install.ps1 | iex                              # client
#   $env:TETHER_COMPONENT='agent'; irm https://raw.githubusercontent.com/aceaura/tether/main/infra/install.ps1 | iex
# Env: TETHER_COMPONENT (client|agent|all), TETHER_VERSION (e.g. v0.1.0, default latest),
#      TETHER_RELAY_URL, TETHER_INSTALL_DIR (default %USERPROFILE%\.tether\bin), TETHER_RELEASE_BASE.
# Wrapped in a scriptblock so `exit`/errors under `iex` do not close the caller's shell.
& {
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'aceaura/tether'
$component = if ($env:TETHER_COMPONENT) { $env:TETHER_COMPONENT } else { 'client' }
$version = if ($env:TETHER_VERSION) { $env:TETHER_VERSION } else { 'latest' }
$releaseBase = if ($env:TETHER_RELEASE_BASE) { $env:TETHER_RELEASE_BASE }
  elseif ($version -eq 'latest') { "https://github.com/$repo/releases/latest/download" }
  else { "https://github.com/$repo/releases/download/$version" }

$bins = switch ($component) {
  'client' { @('tether-control', 'tether-control-daemon') }
  'agent' { @('tether-agent') }
  'all' { @('tether-control', 'tether-control-daemon', 'tether-agent') }
  default { throw "unknown component '$component' (want client|agent|all)" }
}

# PROCESSOR_ARCHITEW6432 is set when a 32-bit/emulated host runs on a 64-bit OS.
$cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$arch = switch -Regex ($cpu) {
  'ARM64' { 'arm64' }
  'AMD64|x64' { 'amd64' }
  default { throw "unsupported arch: $cpu" }
}

$installDir = if ($env:TETHER_INSTALL_DIR) { $env:TETHER_INSTALL_DIR } else { Join-Path $env:USERPROFILE '.tether\bin' }
$tetherHome = Join-Path $env:USERPROFILE '.tether'
New-Item -ItemType Directory -Force -Path $installDir, $tetherHome | Out-Null

Write-Host "tether installer: component=$component target=windows/$arch version=$version"
$sums = @{}
# Download to a file: on 5.1 a non-text Content-Type makes .Content a byte[] (GitHub serves octet-stream).
$sumsFile = Join-Path $installDir '.SHA256SUMS'
Invoke-WebRequest -Uri "$releaseBase/SHA256SUMS" -OutFile $sumsFile -UseBasicParsing
$sumsText = [IO.File]::ReadAllText($sumsFile)
Remove-Item -Force $sumsFile
$sumsText -split "`n" | ForEach-Object {
  $p = $_.Trim() -split '\s+', 2
  if ($p.Count -eq 2) { $sums[($p[1] -replace '^\*', '' -replace '^\./', '')] = $p[0].ToLower() }
}

foreach ($b in $bins) {
  $asset = "$b-windows-$arch.exe"
  $dst = Join-Path $installDir "$b.exe"
  $tmp = Join-Path $installDir ".$b.new.exe"
  $old = $null
  Write-Host "downloading $asset ..."
  Invoke-WebRequest -Uri "$releaseBase/$asset" -OutFile $tmp -UseBasicParsing
  if (-not $sums.ContainsKey($asset)) { Remove-Item -Force $tmp; throw "$asset not listed in SHA256SUMS" }
  $got = (Get-FileHash -Algorithm SHA256 $tmp).Hash.ToLower()
  if ($got -ne $sums[$asset]) { Remove-Item -Force $tmp; throw "checksum mismatch for $asset (want $($sums[$asset]), got $got)" }
  # A running exe cannot be overwritten but can be renamed aside.
  if (Test-Path $dst) {
    $old = Join-Path $installDir ".$b.old.exe"
    Remove-Item -Force $old -ErrorAction SilentlyContinue
    try { Move-Item -Force $dst $old } catch { Remove-Item -Force $tmp; throw "cannot replace $dst (is it running? stop it first): $_" }
  }
  Move-Item -Force $tmp $dst
  if ($old) { Remove-Item -Force $old -ErrorAction SilentlyContinue; $old = $null }
  Write-Host "[ok] $dst (sha256 verified)"
}

# User PATH lives in HKCU\Environment; new shells pick it up, this session gets it too.
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not $userPath) { $userPath = '' }
if (($userPath -split ';') -notcontains $installDir) {
  [Environment]::SetEnvironmentVariable('Path', (($userPath.TrimEnd(';') + ';' + $installDir).TrimStart(';')), 'User')
  Write-Host "[ok] added $installDir to user PATH"
}
if (($env:Path -split ';') -notcontains $installDir) { $env:Path = "$env:Path;$installDir" }

$configPath = Join-Path $tetherHome 'config'
$relay = $env:TETHER_RELAY_URL
$hasRelay = (Test-Path $configPath) -and (Select-String -Path $configPath -Pattern '^TETHER_RELAY_URL=' -Quiet)
if (-not $relay -and $hasRelay) {
  $relay = ((Select-String -Path $configPath -Pattern '^TETHER_RELAY_URL=(.*)$' | Select-Object -First 1).Matches[0].Groups[1].Value).Trim()
}
if (-not $relay -and [Environment]::UserInteractive) {
  try { $relay = Read-Host 'relay URL (wss://... or tether1:<region>:<apiId>, empty to skip)' } catch { $relay = '' }
}
if ($relay -and -not $hasRelay) {
  $lines = @()
  if (Test-Path $configPath) { $lines = @(Get-Content $configPath) } else { $lines = @('# tether config (env vars override)') }
  $lines += "TETHER_RELAY_URL=$relay"
  # Write UTF-8 without BOM so the Go KEY=VALUE parser sees a clean first key.
  [IO.File]::WriteAllText($configPath, (($lines -join "`n") + "`n"), (New-Object Text.UTF8Encoding $false))
  Write-Host "[ok] relay URL saved to $configPath"
}

Write-Host ''
Write-Host 'Install complete. Open a new terminal if the commands are not found.'
if ($bins -contains 'tether-agent') {
  $r = if ($relay) { " -relay '$relay'" } else { '' }
  Write-Host "Remote host: tether-agent$r   (prints a pair code)"
  Write-Host '  advanced: -mode auto|gui|shell -policy readonly|confirm|auto -ttl 2h -idle 15m -pair-ttl 5m -name <label>   (full list: tether-agent -h)'
}
if ($bins -contains 'tether-control') { Write-Host 'Local machine: tether-control connect <pair-code>' }
if (-not $relay) { Write-Host "Note: no relay URL saved; set TETHER_RELAY_URL or write it into $configPath." }
}
