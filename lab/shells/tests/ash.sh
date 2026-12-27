#!/usr/bin/env bash
# busybox ash: not supported by envmgr; run works, the bash code evaluates.
. "${LAB_DIR:-/opt/lab}/lib.sh"
. "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"

# The lab's ash is "busybox ash"; its name as a user knows it is "ash".
ot_run ash
ot_posix_eval ash
ot_shell_refused ash /bin/ash ash
ot_shell_fallback ash
ot_bash_fallback ash /bin/ash

ot_env_file from-startup busybox ash -i
printf 'export PATH=/opt/lab/bin:$PATH\nexport MY_API_URL=from-startup\n' >"$HOME/.profile"
ot_startup "startup: login ~/.profile overrides 'run'" from-startup busybox ash -l -i
