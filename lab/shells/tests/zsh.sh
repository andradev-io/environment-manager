#!/usr/bin/env bash
# zsh: the body of bash.sh with zsh's startup files, then what only zsh has:
# a ZDOTDIR of the user's own and the hook's check before a command runs.
SH=zsh
. "${LAB_DIR:-/opt/lab}/lib.sh"

HOOK_AS=zsh
RC=$HOME/.zshrc
d_use() { echo "eval \"\$(envmgr use $1)\""; }
d_deactivate() { echo 'eval "$(envmgr deactivate)"'; }
d_follow() { echo 'eval "$(envmgr follow)"'; }
d_setenv() { echo "export $1='$2'"; }
d_prepend_path() { echo 'export PATH="/opt/rcbin:$PATH"'; }
d_status() { echo "labmark \"$1-\$?\""; }
d_hostile() {
  cat <<'EOR'
export MY_API_URL=hostile API_KEY=hostile GCP_PROJECT=hostile
export GREETING=hostile RC_LOADED=yes
EOR
}
d_extra() {
  sh_stop
  # A startup file written to break the init code.
  cp "$RC" "$RC.keep"
  cat >>"$RC" <<'EOR'
setopt nounset noclobber errreturn
alias export=false unset=false rm=false builtin=false
export() { :; }
rm() { :; }
EOR
  if sh_start_shell zsh; then
    enter dev
    check_env "rc with aliases and functions over export: profile wins" MY_API_URL "$DEV_URL"
    check_unset "rc with aliases and functions: no shadow copy left" ENVMGR_SHELL_SET_MY_API_URL
    leave
  else
    fail "shell starts with a rc that redefines export" "no answer"
  fi
  sh_stop
  cp "$RC.keep" "$RC"
  echo 'typeset -rx MY_API_URL=locked' >>"$RC"
  sh_start_shell zsh || { fail "shell starts with a readonly rc"; return; }
  enter dev
  check_env "rc makes a variable readonly: the others are still set" API_KEY fake-dev-key
  local got
  got=$(sh_env MY_API_URL)
  if [ "$got" = "$DEV_URL" ]; then
    pass "rc makes a variable readonly: profile wins"
  elif sh_capture | grep -qiE 'envmgr.*(MY_API_URL|read.?only)|read-only variable'; then
    pass "rc makes a variable readonly: the user is warned"
  else
    fail "rc makes a variable readonly: the user is warned" "MY_API_URL='$got' in the profile shell, no message"
  fi
  leave
  sh_stop
  cp "$RC.keep" "$RC"

  # The user keeps the startup files in ZDOTDIR, set by ~/.zshenv.
  local z=$HOME/.config/zsh
  mkdir -p "$z"
  printf 'export ZDOTDIR=%s\n' "$z" >"$HOME/.zshenv"
  { printf 'PS1="zd%%%% "\nHISTFILE=$ZDOTDIR/.history\nSAVEHIST=100\nHISTSIZE=100\nexport ZD_LOADED=yes\n'; d_hostile; } >"$z/.zshrc"
  sh_start_shell zsh || { fail "zsh with ZDOTDIR starts"; return; }
  enter dev
  check_env "ZDOTDIR: the user's .zshrc loads in the profile shell" ZD_LOADED yes
  check_env "ZDOTDIR: profile wins" MY_API_URL "$DEV_URL"
  sh_send 'labmark "zd-$ZDOTDIR"'
  expect "ZDOTDIR: unchanged inside" "zd-$z"
  sh_send 'labmark "hf-$HISTFILE"'
  expect "ZDOTDIR: HISTFILE is the user's, not in the temporary folder" "hf-$z/.history"
  enter external
  check_env "ZDOTDIR: nested shell" MY_API_URL "$EXT_URL"
  check_env "ZDOTDIR: nested shell loads the user's .zshrc" ZD_LOADED yes
  leave
  leave
  sh_stop
  envmgr hook zsh --install >/dev/null 2>&1
  # The installer follows ZDOTDIR only when its own environment has it.
  ZDOTDIR=$z envmgr hook zsh --install >/dev/null 2>&1
  same "ZDOTDIR: hook installs into the user's .zshrc" "$(grep -c '^# >>> envmgr hook >>>' "$z/.zshrc")" 1
  ZDOTDIR=$z envmgr hook zsh --uninstall >/dev/null 2>&1
  envmgr hook zsh --uninstall >/dev/null 2>&1
  rm -f "$HOME/.zshenv"

  # The hook checks before a command runs: no extra Enter needed.
  cp "$RC.plain" "$RC"
  envmgr hook zsh --install >/dev/null 2>&1
  envmgr select --none 2>/dev/null
  sh_start_shell zsh || { fail "hooked zsh starts"; return; }
  envmgr select dev 2>/dev/null
  check_env "hook: the very next command sees a new selection" MY_API_URL "$DEV_URL"
  envmgr select external 2>/dev/null
  check_env "hook: and a changed one" MY_API_URL "$EXT_URL"
  envmgr select --none 2>/dev/null
  sh_stop
}

. "$(dirname "${BASH_SOURCE[0]}")/bash.sh"
