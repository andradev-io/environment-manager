#!/usr/bin/env bash
# ksh93: not supported by envmgr; run works, the bash code evaluates.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_posix ksh93

echo 'export MY_API_URL=from-startup' >"$HOME/.kshrc"
ot_startup "startup: ~/.kshrc overrides 'run'" from-startup ksh93 -i
: >"$HOME/.kshrc"
ot_env_file from-startup ksh93 -i
ot_login_profile .profile from-startup ksh93 -i
