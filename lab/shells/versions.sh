#!/usr/bin/env bash
# Prints envmgr, tmux and every shell of LAB_SHELLS with its version.
set -u
LAB_NO_TEST=1
. "${LAB_DIR:-/opt/lab}/lib.sh"

tmp=$(mktemp -d /tmp/lab-versions.XXXXXX)
lab_sandbox "$tmp"
printf '%-8s %s\n' envmgr "$(envmgr version 2>&1 | head -n 1)"
printf '%-8s %s\n' tmux "$(tmux -V)"
status=0
for e in "${LAB_SHELLS[@]}"; do
  name=${e%%|*}
  read -ra cmd <<<"${e##*|}"
  if out=$("${cmd[@]}" 2>&1) || [ "$name" = ash ]; then
    printf '%-8s %s\n' "$name" "$(head -n 1 <<<"$out" | tr '\t' ' ')"
  else
    printf '%-8s NOT AVAILABLE\n' "$name"
    status=1
  fi
done
rm -rf -- "$tmp"
exit "$status"
