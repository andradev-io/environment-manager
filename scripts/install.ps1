<#
.SYNOPSIS
  Install envmgr from the latest GitHub release (Windows).
.DESCRIPTION
  irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex

  Environment:
    ENVMGR_VERSION      version to install, e.g. 1.2.0 (default: latest release)
    ENVMGR_INSTALL_DIR  where to put envmgr.exe (default: %LOCALAPPDATA%\envmgr\bin)
    GITHUB_TOKEN        optional, avoids the GitHub anonymous rate limit

  The archive SHA-256 is checked against the release checksums.txt before
  anything is installed. The install directory is added to the user PATH (not
  the machine PATH); no administrator rights are needed.
#>
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'andradev-io/environment-manager'
function Say($m) { Write-Host "envmgr-install: $m" }
function Fail($m) { throw "envmgr-install: $m" }

# Append $dir to the Path value under HKCU:\$subKey and report whether it was
# added. The registry is used directly because [Environment]::Get/Set
# EnvironmentVariable expand %VAR% references and save Path back as a plain
# string; here the existing text and value type are kept as they are.
function Add-UserPath($dir, $subKey = 'Environment') {
  $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($subKey)
  try {
    $raw = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $want = $dir.TrimEnd('\')
    $present = $raw -split ';' | Where-Object { $_ -and [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -eq $want }
    if ($present) { return $false }
    $kind = if ($key.GetValueNames() -contains 'Path') { $key.GetValueKind('Path') } else { [Microsoft.Win32.RegistryValueKind]::ExpandString }
    $new = if (-not $raw) { $dir } elseif ($raw.EndsWith(';')) { "$raw$dir" } else { "$raw;$dir" }
    $key.SetValue('Path', $new, $kind)
  }
  finally { $key.Close() }
  # A registry write does not tell running programs that the environment changed;
  # setting and removing a throwaway user variable makes Windows broadcast it.
  if ($subKey -eq 'Environment') {
    [Environment]::SetEnvironmentVariable('ENVMGR_PATH_REFRESH', '1', 'User')
    [Environment]::SetEnvironmentVariable('ENVMGR_PATH_REFRESH', $null, 'User')
  }
  return $true
}

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  'AMD64' { 'amd64' }
  'ARM64' { 'arm64' }
  default { Fail "unsupported architecture $($env:PROCESSOR_ARCHITECTURE)" }
}

$version = $env:ENVMGR_VERSION
if (-not $version) {
  Say 'looking up the latest release'
  $headers = @{ 'User-Agent' = 'envmgr-install' }
  if ($env:GITHUB_TOKEN) { $headers['Authorization'] = "Bearer $($env:GITHUB_TOKEN)" }
  try { $rel = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -Headers $headers }
  catch {
    # No stable release yet: take the newest pre-release (the list is newest first).
    try { $list = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases?per_page=5" -Headers $headers }
    catch { Fail 'could not find a release (has one been published?)' }
    $rel = $list | ForEach-Object { $_ } | Where-Object { -not $_.draft } | Select-Object -First 1
    if (-not $rel) { Fail 'could not find a release (has one been published?)' }
    Say "no stable release yet; using pre-release $($rel.tag_name)"
  }
  $version = $rel.tag_name
}
$version = $version.TrimStart('v')
if ($version -notmatch '^[0-9A-Za-z.+-]+$') { Fail "invalid version '$version'" }

$installDir = if ($env:ENVMGR_INSTALL_DIR) { $env:ENVMGR_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'envmgr\bin' }
$name = "envmgr_${version}_windows_${arch}.zip"
$base = "https://github.com/$repo/releases/download/v$version"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("envmgr-install-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  Say "downloading $name"
  Invoke-WebRequest -Uri "$base/$name" -OutFile (Join-Path $tmp $name) -UseBasicParsing
  Invoke-WebRequest -Uri "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt') -UseBasicParsing

  $line = Get-Content (Join-Path $tmp 'checksums.txt') | Where-Object { ($_ -split '\s+')[1] -replace '^\*', '' -eq $name } | Select-Object -First 1
  if (-not $line) { Fail "no checksum for $name in checksums.txt; refusing to install" }
  $want = ($line -split '\s+')[0].ToLower()
  $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $name)).Hash.ToLower()
  if ($got -ne $want) { Fail "checksum mismatch for $name (expected $want, got $got)" }
  Say 'checksum ok'

  Expand-Archive -Path (Join-Path $tmp $name) -DestinationPath (Join-Path $tmp 'x') -Force
  $exe = Join-Path $tmp 'x\envmgr.exe'
  if (-not (Test-Path $exe)) { Fail 'envmgr.exe not found in the archive' }

  New-Item -ItemType Directory -Path $installDir -Force | Out-Null
  $dest = Join-Path $installDir 'envmgr.exe'
  # A running envmgr.exe cannot be overwritten but can be renamed (the tray may be running).
  if (Test-Path $dest) {
    # One that still runs (the background agent) cannot be removed: take the next name.
    Remove-Item "$dest.old*" -Force -ErrorAction SilentlyContinue
    $old = 'envmgr.exe.old'
    for ($n = 1; Test-Path (Join-Path $installDir $old); $n++) { $old = "envmgr.exe.old$n" }
    Rename-Item $dest $old -Force
  }
  Copy-Item $exe $dest -Force
  Say "installed envmgr $version to $dest"

  if (Add-UserPath $installDir) {
    $env:Path = "$env:Path;$installDir"
    Say "added $installDir to your user PATH (open a new terminal for other windows)"
  }
  Say 'next: run envmgr setup; update later with: envmgr update'
}
finally {
  Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
