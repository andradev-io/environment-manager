# Tests Add-UserPath from install.ps1 against a throwaway registry key (never the
# real user PATH). Run: powershell -NoProfile -File scripts\install.test.ps1
$ErrorActionPreference = 'Stop'

# Load only the function: running install.ps1 would install envmgr.
$ast = [System.Management.Automation.Language.Parser]::ParseFile((Join-Path $PSScriptRoot 'install.ps1'), [ref]$null, [ref]$null)
$fn = $ast.Find({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Add-UserPath' }, $true)
if (-not $fn) { throw 'Add-UserPath not found in install.ps1' }
Invoke-Expression $fn.Extent.Text

$sub = 'Software\envmgr-pathtest-' + [Guid]::NewGuid().ToString('N')
$failures = 0
function Check($what, $got, $want) {
  if ("$got" -cne "$want") { Write-Host "FAIL $what`: got '$got', want '$want'"; $script:failures++ }
}
function Reset-Key($value, $kind) {
  [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKeyTree($sub, $false)
  $k = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($sub)
  if ($null -ne $value) { $k.SetValue('Path', $value, [Microsoft.Win32.RegistryValueKind]$kind) }
  $k.Close()
}
function Read-Key {
  $k = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($sub)
  try { "$($k.GetValueKind('Path'))|$($k.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames))" }
  finally { $k.Close() }
}

try {
  Reset-Key '%USERPROFILE%\bin;C:\tools' 'ExpandString'
  Check 'added' (Add-UserPath 'C:\envmgr\bin' $sub) $true
  Check '%VAR% and type kept' (Read-Key) 'ExpandString|%USERPROFILE%\bin;C:\tools;C:\envmgr\bin'
  Check 'second run adds nothing' (Add-UserPath 'C:\envmgr\bin\' $sub) $false

  Check 'present through %VAR%' (Add-UserPath "$env:USERPROFILE\bin" $sub) $false

  Reset-Key 'C:\tools;' 'String'
  [void](Add-UserPath 'C:\envmgr\bin' $sub)
  Check 'plain string stays plain, no empty entry' (Read-Key) 'String|C:\tools;C:\envmgr\bin'

  Reset-Key $null $null
  [void](Add-UserPath 'C:\envmgr\bin' $sub)
  Check 'missing Path is created expandable' (Read-Key) 'ExpandString|C:\envmgr\bin'
}
finally { [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKeyTree($sub, $false) }

if ($failures) { Write-Host "$failures failure(s)"; exit 1 }
Write-Host 'install.ps1 PATH tests passed'
