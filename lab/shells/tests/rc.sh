#!/usr/bin/env bash
# rc: not supported by envmgr; run works, no activation code for its syntax.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_run rc
ot_shell_refused rc /usr/bin/rc rc
ot_shell_fallback rc
ot_cannot_eval rc /usr/bin/rc

# Without --shell rc is told it cannot run the code; nothing is evaluated.
if sh_start env SHELL=/usr/bin/rc rc -i && sh_ready; then
  sh_send 'eval `{envmgr use dev}'
  ot_wait "eval: envmgr says rc cannot run the code" 'cannot run envmgr.s activation code'
  check_unset "eval: nothing applied" MY_API_URL
else
  fail "eval: rc starts"
fi
sh_stop

echo 'MY_API_URL=from-startup' >"$HOME/.rcrc"
ot_startup "startup: ~/.rcrc is not read by 'rc -i'" "$OT_URL" rc -i
ot_startup "startup: ~/.rcrc overrides 'run' in a login rc" from-startup rc -l -i
