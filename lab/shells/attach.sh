#!/usr/bin/env bash
# Interactive tmux session with one window per shell, each with its own HOME,
# ENVMGR_HOME and demo profiles. Run by "run.sh --attach".
set -u
LAB_NO_TEST=1
. "${LAB_DIR:-/opt/lab}/lib.sh"

base=$(mktemp -d /tmp/lab-attach.XXXXXX)
tm() { tmux -L attach -f "$LAB_DIR/tmux.conf" "$@"; }

cat >"$base/help" <<'EOF'
envmgr shell lab. Demo profiles (fake values) in every window: dev, external, tricky.

  envmgr list
  envmgr shell dev                  bash, zsh, fish, pwsh ("exit" returns)
  eval "$(envmgr use dev)"          bash, zsh (and POSIX shells with --shell bash)
  envmgr run dev -- printenv MY_API_URL      any shell

tmux: Ctrl-b n / p   next / previous window     Ctrl-b w   list windows
      Ctrl-b [       scroll (q leaves)          Ctrl-b d   leave: removes the lab
EOF
tm new-session -d -s lab -n help bash -c 'cat "$1"; exec sleep infinity' _ "$base/help" || exit 1

for e in "${LAB_SHELLS[@]}"; do
  name=${e%%|*}
  read -ra cmd <<<"$(lab_shell_cmd "$name")"
  (
    lab_sandbox "$base/$name"
    cd "$HOME" || exit 1
    lab_demo_profiles >/dev/null 2>&1 || echo "attach.sh: no demo profiles for $name" >&2
    export SHELL
    SHELL=$(command -v "${cmd[0]}")
    env_args=()
    for v in $(compgen -e); do
      case $v in TMUX | TMUX_PANE | _) ;; *) env_args+=("$v=${!v}") ;; esac
    done
    tm new-window -d -t lab: -n "$name" -c "$HOME" env -i "${env_args[@]}" "${cmd[@]}"
  )
done
tm attach -t lab
tm kill-server 2>/dev/null
rm -rf -- "$base"
