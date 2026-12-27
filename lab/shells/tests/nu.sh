#!/usr/bin/env bash
# nushell: not supported by envmgr; run works, 'nu -e' can set values again after config.nu.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_run nu
ot_shell_refused nu /usr/local/bin/nu nu nushell
ot_shell_fallback nu
ot_cannot_eval nu /usr/local/bin/nu

cat >"$XDG_CONFIG_HOME/nushell/config.nu" <<'NU'
$env.config.show_banner = false
$env.MY_API_URL = "from-startup"
$env.FROM_CONFIG = "loaded"
def userfn [] { "userfn-works" }
NU
ot_startup "startup: config.nu overrides 'run'" from-startup nu
ot_check "startup: 'nu -c' does not read config.nu" "$OT_URL" "$(envmgr run dev -- nu -c '^printenv MY_API_URL' 2>&1)"

# Run code after config.nu and stay interactive. The values travel in the
# environment (ENVMGR_SHELL_SET_*, as "envmgr shell" does), the code names them.
code='$env.MY_API_URL = $env.ENVMGR_SHELL_SET_MY_API_URL; $env.GREETING = $env.ENVMGR_SHELL_SET_GREETING; hide-env ENVMGR_SHELL_SET_MY_API_URL ENVMGR_SHELL_SET_GREETING'
export ENVMGR_SHELL_SET_MY_API_URL=$OT_URL ENVMGR_SHELL_SET_GREETING=$LAB_TRICKY
for flags in '-e' '--execute' '-l -e'; do
  # shellcheck disable=SC2086
  if sh_start envmgr run dev -- nu $flags "$code" && sh_ready; then
    check_env "reapply: nu $flags wins over config.nu" MY_API_URL "$OT_URL"
    check_env "reapply: nu $flags, tricky value exact" GREETING "$LAB_TRICKY"
    check_env "reapply: nu $flags keeps the rest of config.nu" FROM_CONFIG loaded
    check_unset "reapply: nu $flags removes the carrier variable" ENVMGR_SHELL_SET_MY_API_URL
    sh_send 'userfn'
    ot_wait "reapply: nu $flags, commands of config.nu still defined" 'userfn-works'
    sh_send 'exit 3'
    ot_check "reapply: nu $flags stays interactive, exit status comes back" 3 "$(sh_wait_exit)"
  else
    fail "reapply: nu $flags stays interactive"
  fi
  sh_stop
done
