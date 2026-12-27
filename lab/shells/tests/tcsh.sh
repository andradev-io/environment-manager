#!/usr/bin/env bash
# tcsh: not supported by envmgr; run works, use is refused.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_run tcsh
ot_shell_refused tcsh /usr/bin/tcsh tcsh
ot_shell_fallback tcsh
ot_cannot_eval tcsh /usr/bin/tcsh

# Without --shell tcsh is told it cannot run the code; nothing is evaluated.
if sh_start env SHELL=/usr/bin/tcsh tcsh && sh_ready; then
  sh_send 'eval `envmgr use dev`'
  ot_wait "eval: envmgr says tcsh cannot run the code" 'cannot run envmgr.s activation code'
  check_unset "eval: nothing applied" MY_API_URL
  check_unset "eval: profile name not set either" ENVMGR_PROFILE
  if sh_capture | grep -q 'activated profile'; then
    fail "eval: no success message"
  else
    pass "eval: no success message"
  fi
else
  fail "eval: tcsh starts"
fi
sh_stop

if sh_start env SHELL=/usr/bin/tcsh API_KEY=orig tcsh && sh_ready; then
  sh_send 'eval `envmgr use dev`'
  check_env "eval: the existing value stays" API_KEY orig
  check_unset "eval: with a variable already set, nothing applied" MY_API_URL
else
  fail "eval: tcsh starts again"
fi
sh_stop

echo 'setenv MY_API_URL from-startup' >"$HOME/.cshrc"
ot_startup "startup: ~/.cshrc overrides 'run'" from-startup tcsh
ot_check "startup: ~/.cshrc overrides even 'tcsh -c' under 'run'" from-startup "$(envmgr run dev -- tcsh -c 'printenv MY_API_URL' 2>&1)"
ot_check "startup: 'tcsh -f -c' keeps the profile value" "$OT_URL" "$(envmgr run dev -- tcsh -f -c 'printenv MY_API_URL' 2>&1)"
echo 'setenv MY_API_URL from-tcshrc' >"$HOME/.tcshrc"
ot_startup "startup: ~/.tcshrc is read instead of ~/.cshrc" from-tcshrc tcsh
