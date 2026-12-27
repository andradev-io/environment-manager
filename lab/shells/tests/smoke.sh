#!/usr/bin/env bash
# Every shell of LAB_SHELLS starts in tmux under "envmgr run", answers the
# helpers and passes the profile on to its children.
. "${LAB_DIR:-/opt/lab}/lib.sh"

for entry in "${LAB_SHELLS[@]}"; do
  name=${entry%%|*}
  read -ra cmd <<<"$(lab_shell_cmd "$name")"
  if sh_start envmgr run dev -- "${cmd[@]}" && sh_ready; then
    check_env "$name starts and passes the profile on" MY_API_URL http://dev.example.test:3000
  else
    fail "$name starts and passes the profile on" "no answer from the shell"
  fi
  sh_stop
done
