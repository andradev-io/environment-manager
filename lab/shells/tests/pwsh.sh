#!/usr/bin/env bash
# PowerShell 7 on Linux: the body of bash.sh with PowerShell's syntax, then what
# only PowerShell has: a strict profile and use without --shell.
SH=pwsh
. "${LAB_DIR:-/opt/lab}/lib.sh"

HOOK_AS=powershell
RC=$XDG_CONFIG_HOME/powershell/Microsoft.PowerShell_profile.ps1
: >"$RC"
d_use() { echo "envmgr use $1 --shell powershell | Invoke-Expression"; }
d_deactivate() { echo 'envmgr deactivate --shell powershell | Invoke-Expression'; }
d_follow() { echo 'envmgr follow --shell powershell | Invoke-Expression'; }
d_setenv() { echo "\$env:$1 = '$2'"; }
d_prepend_path() { echo '$env:PATH = "/opt/rcbin:" + $env:PATH'; }
d_status() { echo "labmark \"$1-\$LASTEXITCODE\""; }
d_hostile() {
  cat <<'EOR'
$env:MY_API_URL = 'hostile'
$env:API_KEY = 'hostile'
$env:GCP_PROJECT = 'hostile'
$env:GREETING = 'hostile'
$env:RC_LOADED = 'yes'
EOR
}
d_extra() {
  sh_stop
  cp "$RC.plain" "$RC"
  cat >>"$RC" <<'EOR'
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
function labprofile { 'x' }
function envmgr_noop { }
$n = 'left over'; $s = 'left over'; $v = 'left over'
$env:MY_API_URL = 'hostile'
EOR
  if sh_start_shell pwsh; then
    enter dev
    check_env "strict profile: profile wins" MY_API_URL "$DEV_URL"
    check_unset "strict profile: no shadow copy left" ENVMGR_SHELL_SET_MY_API_URL
    leave
  else
    fail "pwsh with a strict profile starts"
  fi
  sh_stop
  cp "$RC.plain" "$RC"

  sh_start_shell pwsh || { fail "pwsh restarts"; return; }
  # The --shell is left out while $SHELL is bash (documented: the default on
  # Linux comes from $SHELL). Nothing may be half applied.
  sh_send 'envmgr use dev | Invoke-Expression'
  sh_sync
  local got
  got=$(sh_env MY_API_URL)
  if [ "$got" = "<unset>" ]; then
    pass "use without --shell under SHELL=bash changes nothing"
  else
    fail "use without --shell under SHELL=bash changes nothing" "got '$got'"
  fi
  sh_send '$env:SHELL = (Get-Command pwsh).Source'
  sh_send 'envmgr use dev | Invoke-Expression'
  sh_sync
  got=$(sh_env MY_API_URL)
  if [ "$got" = "$DEV_URL" ]; then
    pass "use without --shell under SHELL=pwsh"
  else
    fail "use without --shell under SHELL=pwsh" "MY_API_URL=$got"
  fi
  # An empty value is kept by pwsh 7.7, both in "envmgr shell" and through
  # "use" (Windows PowerShell 5.1 removes the variable).
  envmgr set empty E '' 2>/dev/null
  enter empty
  check_env "shell: an empty value stays empty" E ''
  leave
  sh_send "$(d_use empty)"
  check_env "use: an empty value stays empty" E ''
  sh_send "$(d_deactivate)"
  check_unset "use: deactivate removes the empty variable" E
  envmgr profile delete empty >/dev/null 2>&1
  sh_stop
}

. "$(dirname "${BASH_SOURCE[0]}")/bash.sh"
