#!/usr/bin/env bash
# dash: not supported by envmgr; run works, the bash code evaluates.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_posix dash

# --shell sh is accepted (not in the help) and means bash: "envmgr shell" then
# starts bash, not sh, while SHELL=/bin/sh is refused.
ot_refusal "shell with SHELL=/bin/sh" env SHELL=/bin/sh envmgr shell dev
ot_check "shell with SHELL=/bin/sh: message" \
  'your shell (SHELL="/bin/sh") is not bash, zsh or fish; choose one with --shell; or run it with the profile: envmgr run dev -- sh' "$ot_last_err"
if sh_start_shell dash; then
  sh_send 'envmgr shell dev --shell sh'
  sh_ready
  sh_send 'echo "bv=${BASH_VERSION:+bash}="'
  ot_wait "finding: 'shell --shell sh' starts bash, not sh" 'bv=bash='
else
  fail "dash starts"
fi
sh_stop

ot_env_file from-startup dash -i
ot_login_profile .profile from-startup dash -i
