#!/usr/bin/env bash
# elvish: not supported by envmgr; run works, 'elvish -rc FILE' can set values again after rc.elv.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_run elvish
ot_shell_refused elvish /usr/bin/elvish elvish
ot_shell_fallback elvish
ot_cannot_eval elvish /usr/bin/elvish

rc=$XDG_CONFIG_HOME/elvish/rc.elv
cat >"$rc" <<'ELV'
set-env MY_API_URL from-startup
set-env FROM_RC loaded
var rcvar = rcvar-works
fn userfn { echo userfn-works }
use str
ELV
ot_startup "startup: rc.elv overrides 'run'" from-startup elvish
ot_check "startup: 'elvish -c' does not read rc.elv" "$OT_URL" "$(envmgr run dev -- elvish -c 'printenv MY_API_URL' 2>&1)"

# A temporary rc file in place of rc.elv: concat.elv is the user's text plus
# the values; eval.elv evaluates the user's file and hands its names to the
# prompt, then sets the values.
init=$(cat <<'ELV'
set-env MY_API_URL (get-env ENVMGR_SHELL_SET_MY_API_URL)
set-env GREETING (get-env ENVMGR_SHELL_SET_GREETING)
unset-env ENVMGR_SHELL_SET_MY_API_URL
unset-env ENVMGR_SHELL_SET_GREETING
ELV
)
{ cat "$rc"; printf '\n%s\n' "$init"; } >"$LAB_TMP/concat.elv"
{
  cat <<'ELV'
var ns
eval &on-end={|n| set ns = $n } (slurp < $E:XDG_CONFIG_HOME/elvish/rc.elv)
var names = [&]
for k [(keys $ns)] { set names[$k] = $ns[$k] }
edit:add-vars $names
ELV
  printf '%s\n' "$init"
} >"$LAB_TMP/eval.elv"

export ENVMGR_SHELL_SET_MY_API_URL=$OT_URL ENVMGR_SHELL_SET_GREETING=$LAB_TRICKY
for f in concat eval; do
  if sh_start envmgr run dev -- elvish -rc "$LAB_TMP/$f.elv" && sh_ready; then
    check_env "reapply: -rc $f.elv wins over rc.elv" MY_API_URL "$OT_URL"
    check_env "reapply: -rc $f.elv, tricky value exact" GREETING "$LAB_TRICKY"
    check_env "reapply: -rc $f.elv keeps the rest of rc.elv" FROM_RC loaded
    check_unset "reapply: -rc $f.elv removes the carrier variable" ENVMGR_SHELL_SET_MY_API_URL
    sh_send 'userfn; echo $rcvar; str:to-upper abc'
    ot_wait "reapply: -rc $f.elv keeps functions of rc.elv" '^userfn-works'
    ot_wait "reapply: -rc $f.elv keeps variables of rc.elv" '^rcvar-works'
    ot_wait "reapply: -rc $f.elv keeps modules of rc.elv" 'ABC'
  else
    fail "reapply: elvish -rc $f.elv stays interactive"
  fi
  sh_stop
done
