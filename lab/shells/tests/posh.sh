#!/usr/bin/env bash
# posh: not supported by envmgr; run works, the bash code evaluates.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_posix posh

ot_env_file "$OT_URL" posh -i
ot_login_profile .profile from-startup posh -i
