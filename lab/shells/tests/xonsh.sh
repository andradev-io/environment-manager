#!/usr/bin/env bash
# xonsh: not supported by envmgr; run works, 'xonsh --rc ...' can set values again after the rc files.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_run xonsh
ot_shell_refused xonsh /usr/bin/xonsh xonsh
ot_shell_fallback xonsh
ot_cannot_eval xonsh /usr/bin/xonsh

conf=$XDG_CONFIG_HOME/xonsh
mkdir -p "$conf/rc.d" "$LAB_TMP/init.d"
printf "\$MY_API_URL = 'from-startup'\n\$FROM_RC = 'loaded'\ndef userfn(): print('userfn-works')\n" >>"$HOME/.xonshrc"
ot_startup "startup: ~/.xonshrc overrides 'run'" from-startup xonsh
ot_check "startup: 'xonsh -c' does not read ~/.xonshrc" "$OT_URL" "$(envmgr run dev -- xonsh -c 'printenv MY_API_URL' 2>&1)"

echo "\$FROM_XDG = 'loaded'" >"$conf/rc.xsh"
printf "\$MY_API_URL = 'from-rcd'\n\$FROM_RCD = 'loaded'\n" >"$conf/rc.d/a.xsh"
cat >"$LAB_TMP/init.d/init.xsh" <<'XSH'
$MY_API_URL = $ENVMGR_SHELL_SET_MY_API_URL
$GREETING = $ENVMGR_SHELL_SET_GREETING
del $ENVMGR_SHELL_SET_MY_API_URL
del $ENVMGR_SHELL_SET_GREETING
XSH
ot_check "startup: 'xonsh -c' does read rc.d, which overrides" from-rcd "$(envmgr run dev -- xonsh -c 'printenv MY_API_URL' 2>&1)"
export ENVMGR_SHELL_SET_MY_API_URL=$OT_URL ENVMGR_SHELL_SET_GREETING=$LAB_TRICKY

# A directory is loaded after every file, so the init code has to be in a
# directory of its own, named after rc.d, to win over rc.d.
if sh_start envmgr run dev -- xonsh --rc "$conf/rc.xsh" "$HOME/.xonshrc" "$conf/rc.d" "$LAB_TMP/init.d" && sh_ready; then
  check_env "reapply: --rc wins over rc.xsh, .xonshrc and rc.d" MY_API_URL "$OT_URL"
  check_env "reapply: tricky value exact" GREETING "$LAB_TRICKY"
  check_env "reapply: ~/.xonshrc still loaded" FROM_RC loaded
  check_env "reapply: rc.xsh still loaded" FROM_XDG loaded
  check_env "reapply: rc.d still loaded" FROM_RCD loaded
  check_unset "reapply: carrier variable removed" ENVMGR_SHELL_SET_MY_API_URL
  sh_send 'userfn()'
  ot_wait "reapply: functions of ~/.xonshrc still defined" '^userfn-works'
else
  fail "reapply: xonsh --rc stays interactive"
fi
sh_stop

# Shorter forms are not enough.
ot_startup "reapply: init code as a file loses to rc.d" from-rcd xonsh --rc "$HOME/.xonshrc" "$conf/rc.d" "$LAB_TMP/init.d/init.xsh"
if sh_start envmgr run dev -- xonsh --rc "$HOME/.xonshrc" && sh_ready; then
  check_unset "reapply: --rc drops the default rc.xsh" FROM_XDG
  check_unset "reapply: --rc drops the default rc.d" FROM_RCD
else
  fail "reapply: xonsh --rc ~/.xonshrc starts"
fi
