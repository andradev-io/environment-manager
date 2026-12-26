#!/usr/bin/env bash
# fish: the body of bash.sh with fish's syntax, then what only fish has:
# conf.d, universal variables, *PATH list variables and fish's own mistakes.
SH=fish
. "${LAB_DIR:-/opt/lab}/lib.sh"

HOOK_AS=fish
RC=$XDG_CONFIG_HOME/fish/config.fish
d_use() { echo "envmgr use $1 --shell fish | source"; }
d_deactivate() { echo 'envmgr deactivate --shell fish | source'; }
d_follow() { echo 'envmgr follow --shell fish | source'; }
d_setenv() { echo "set -gx $1 '$2'"; }
d_prepend_path() { echo 'set -gx PATH /opt/rcbin $PATH'; }
d_status() { echo "labmark \"$1-\$status\""; }
d_hostile() {
  cat <<'EOR'
set -gx MY_API_URL hostile
set -gx API_KEY hostile
set -gx GCP_PROJECT hostile
set -gx GREETING hostile
set -gx RC_LOADED yes
EOR
}
d_extra() {
  sh_stop
  mkdir -p "$XDG_CONFIG_HOME/fish/conf.d"
  printf 'set -gx MY_API_URL hostile-confd\nset -gx CONFD_LOADED yes\n' >"$XDG_CONFIG_HOME/fish/conf.d/zz.fish"
  # A global that is not exported, and a universal variable.
  printf 'set -g API_KEY not-exported\n' >>"$RC"
  if sh_start_shell fish; then
    sh_send 'set -Ux GCP_PROJECT universal'
    sh_sync
    enter dev
    check_env "conf.d still loads" CONFD_LOADED yes
    check_env "conf.d export loses to the profile" MY_API_URL "$DEV_URL"
    check_env "non-exported global in config.fish loses to the profile" API_KEY fake-dev-key
    check_env "universal variable loses to the profile" GCP_PROJECT demo-dev
    leave
    check_env "universal variable is back outside" GCP_PROJECT universal
    sh_send 'set -e -U GCP_PROJECT'
    sh_sync
  else
    fail "fish with conf.d starts"
  fi
  sh_stop
  rm -rf "$XDG_CONFIG_HOME/fish/conf.d"
  cp "$RC.plain" "$RC"

  sh_start_shell fish || { fail "fish restarts"; return; }
  # A fish user who leaves out "--shell fish" while $SHELL is bash. Documented:
  # outside Windows the default shell comes from $SHELL, so this is recorded,
  # not failed. fish has "export" but no "unset": the result is half applied.
  sh_send 'envmgr use dev | source'
  sh_sync
  local got
  got=$(sh_env MY_API_URL)
  if [ "$got" = "$DEV_URL" ]; then
    sh_send 'envmgr deactivate | source'
    got=$(sh_env MY_API_URL)
    skip "use without --shell under SHELL=bash" "documented default from \$SHELL; bash code half works in fish: after deactivate MY_API_URL=$got"
  else
    pass "use without --shell under SHELL=bash changes nothing"
  fi
  sh_send "$(d_deactivate)"

  # A variable fish itself does not allow to be set.
  envmgr set ro status boom 2>/dev/null
  envmgr set ro AFTER yes 2>/dev/null
  clear_screen
  enter ro
  check_env "profile with a name fish reserves (status): the other variables are set" AFTER yes
  leave
  envmgr profile delete ro >/dev/null 2>&1
  sh_stop
}

. "$(dirname "${BASH_SOURCE[0]}")/bash.sh"
