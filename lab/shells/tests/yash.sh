#!/usr/bin/env bash
# yash: not supported by envmgr; run works, the bash code evaluates.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

ot_posix yash

echo 'export MY_API_URL=from-startup' >"$HOME/.yashrc"
ot_startup "startup: ~/.yashrc overrides 'run'" from-startup yash -i
: >"$HOME/.yashrc"
# yash reads $ENV only in POSIX mode, and ~/.yash_profile (not ~/.profile) at login.
ot_env_file "$OT_URL" yash -i
ot_login_profile .profile "$OT_URL" yash -i
ot_login_profile .yash_profile from-startup yash -i
