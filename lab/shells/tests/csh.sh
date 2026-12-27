#!/usr/bin/env bash
# csh: not supported by envmgr; run works, use is refused.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_run csh
ot_shell_refused csh /usr/bin/csh csh
ot_shell_fallback csh
ot_cannot_eval csh /usr/bin/csh

# Without --shell csh is told it cannot run the code; nothing is evaluated.
if sh_start env SHELL=/usr/bin/csh bsd-csh -i && sh_ready; then
  sh_send 'eval `envmgr use dev`'
  ot_wait "eval: envmgr says csh cannot run the code" 'cannot run envmgr.s activation code'
  check_unset "eval: nothing applied" MY_API_URL
  check_unset "eval: profile name not set either" ENVMGR_PROFILE
  if sh_capture | grep -q 'activated profile'; then
    fail "eval: no success message"
  else
    pass "eval: no success message"
  fi
else
  fail "eval: csh starts"
fi
sh_stop

if sh_start env SHELL=/usr/bin/csh API_KEY=orig bsd-csh -i && sh_ready; then
  sh_send 'eval `envmgr use dev`'
  check_env "eval: the existing value stays" API_KEY orig
  check_unset "eval: with a variable already set, nothing applied" MY_API_URL
else
  fail "eval: csh starts again"
fi
sh_stop

echo 'setenv MY_API_URL from-startup' >"$HOME/.cshrc"
ot_startup "startup: ~/.cshrc overrides 'run'" from-startup bsd-csh -i
ot_check "startup: ~/.cshrc overrides even 'bsd-csh -c' under 'run'" from-startup "$(envmgr run dev -- bsd-csh -c 'printenv MY_API_URL' 2>&1)"
ot_check "startup: 'bsd-csh -f -c' keeps the profile value" "$OT_URL" "$(envmgr run dev -- bsd-csh -f -c 'printenv MY_API_URL' 2>&1)"
