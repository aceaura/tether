# tether-agent installer for Windows (no admin required).
#   iwr <base>/install-agent.ps1 | iex
# Non-interactive when TETHER_RELAY_URL is preset:
#   $env:TETHER_RELAY_URL='wss://…'; iwr <base>/install-agent.ps1 | iex
$ErrorActionPreference = 'Stop'

$ReleaseBase = if ($env:TETHER_RELEASE_BASE) { $env:TETHER_RELEASE_BASE } else { 'https://github.com/aceaura/tether/releases/latest/download' }
$InstallDir = Join-Path $env:USERPROFILE '.tether\bin'
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

$arch = if ([Environment]::Is64BitOperatingSystem -and $env:PROCESSOR_ARCHITECTURE -match 'ARM64') { 'arm64' } else { 'amd64' }
$dst = Join-Path $InstallDir 'tether-agent.exe'
# Write .new then rename: overwriting a running exe fails with a sharing violation.
$tmp = Join-Path $InstallDir '.tether-agent.new.exe'
Write-Host "downloading tether-agent-windows-$arch.exe ..."
Invoke-WebRequest -Uri "$ReleaseBase/tether-agent-windows-$arch.exe" -OutFile $tmp -UseBasicParsing
Move-Item -Force $tmp $dst
Write-Host "[ok] binary installed: $dst"

# Put the install dir on the user PATH (persisted in the registry user env, not
# an autostart entry; new shells pick it up, this session gets it too).
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $InstallDir) {
  [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ';' + $InstallDir), 'User')
  Write-Host "[ok] added $InstallDir to user PATH"
}
$env:Path = "$env:Path;$InstallDir"

$relay = $env:TETHER_RELAY_URL
$configPath = Join-Path $env:USERPROFILE '.tether\config'
if (-not $relay -and (Test-Path $configPath)) {
  $relay = (Get-Content $configPath | Where-Object { $_ -match '^TETHER_RELAY_URL=' }) -replace '^TETHER_RELAY_URL=', '' | Select-Object -First 1
}
if (-not $relay) {
  $relay = Read-Host 'relay URL (wss://… or tether1:<region>:<apiId>)'
}
if (-not $relay) {
  Write-Error 'no relay URL. Re-run with $env:TETHER_RELAY_URL preset, or write TETHER_RELAY_URL=<url> into ~/.tether/config.'
  exit 1
}
if (-not (Test-Path $configPath)) {
  Set-Content -Path $configPath -Value "# tether config (env vars override)`nTETHER_RELAY_URL=$relay" -Encoding utf8
  Write-Host "[ok] config written: $configPath"
}

Write-Host ''
Write-Host 'Install complete. Start the agent (default policy: auto):'
Write-Host "    tether-agent -relay '$relay'"
Write-Host 'It prints a pair code; on your local machine run: tether-control connect <code>'