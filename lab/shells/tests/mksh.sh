#!/usr/bin/env bash
# mksh: not supported by envmgr; run works, the bash code evaluates.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_posix mksh

echo 'export MY_API_URL=from-startup' >"$HOME/.mkshrc"
ot_startup "startup: ~/.mkshrc overrides 'run'" from-startup mksh -i
: >"$HOME/.mkshrc"
ot_env_file from-startup mksh -i
ot_login_profile .profile from-startup mksh -i
