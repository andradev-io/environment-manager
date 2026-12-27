# shellcheck shell=bash
# Helpers of the shell lab. A test file is tests/<name>.sh, a bash script whose
# first lines are:
#
#   #!/usr/bin/env bash
#   . "${LAB_DIR:-/opt/lab}/lib.sh"
#
# Sourcing it gives the file a private HOME, XDG folders, ENVMGR_HOME,
# ENVMGR_HOSTS_FILE and tmux server, the demo profiles, and an EXIT trap.
# README.md documents the functions.
#
# attach.sh sources it with LAB_NO_TEST=1 to get the shell list and lab_sandbox
# only.

LAB_DIR=${LAB_DIR:-/opt/lab}
LAB_RESULTS=${LAB_RESULTS:-/results}

# name | command that starts it interactively | command that prints a version
LAB_SHELLS=(
  'bash|bash|bash --version'
  'zsh|zsh|zsh --version'
  'fish|fish|fish --version'
  'pwsh|pwsh -NoLogo|pwsh --version'
  'nu|nu|nu --version'
  'elvish|elvish|elvish -version'
  'xonsh|xonsh|xonsh --version'
  'tcsh|tcsh|tcsh --version'
  'csh|bsd-csh -i|dpkg-query -W csh'
  'dash|dash -i|dpkg-query -W dash'
  'ksh93|ksh93 -i|dpkg-query -W ksh93u+m'
  'mksh|mksh -i|dpkg-query -W mksh'
  'ash|busybox ash -i|busybox'
  'yash|yash -i|yash --version'
  'posh|posh -i|dpkg-query -W posh'
  'rc|rc -i|dpkg-query -W rc'
)

# lab_shell_cmd NAME: the command line (words separated by spaces).
lab_shell_cmd() {
  local e
  for e in "${LAB_SHELLS[@]}"; do
    if [ "${e%%|*}" = "$1" ]; then
      e=${e#*|}
      echo "${e%%|*}"
      return 0
    fi
  done
  return 1
}

# lab_sandbox DIR: create DIR and point HOME, XDG_*, ENVMGR_HOME and
# ENVMGR_HOSTS_FILE into it (exported), with quiet startup files.
lab_sandbox() {
  local d=$1 v
  for v in $(compgen -e); do
    case $v in ENVMGR_*) unset "$v" ;; esac
  done
  unset TMUX TMUX_PANE ZDOTDIR PROMPT_COMMAND ENV BASH_ENV
  export HOME="$d/home" ENVMGR_HOME="$d/envmgr" ENVMGR_HOSTS_FILE="$d/hosts"
  export XDG_CONFIG_HOME="$HOME/.config" XDG_DATA_HOME="$HOME/.local/share"
  export XDG_CACHE_HOME="$HOME/.cache" XDG_STATE_HOME="$HOME/.local/state"
  export XDG_RUNTIME_DIR="$d/run" TERM=${TERM:-screen-256color}
  mkdir -p "$HOME" "$ENVMGR_HOME" "$XDG_CONFIG_HOME/fish" "$XDG_CONFIG_HOME/nushell" \
    "$XDG_CONFIG_HOME/elvish" "$XDG_CONFIG_HOME/powershell" "$XDG_DATA_HOME" "$XDG_RUNTIME_DIR"
  chmod 0700 "$XDG_RUNTIME_DIR"
  printf '127.0.0.1 localhost\n' >"$ENVMGR_HOSTS_FILE"
  # Plain prompts, no first-run wizards or banners.
  printf 'PS1="bash$ "\n' >"$HOME/.bashrc"
  printf 'PS1="zsh%%%% "\n' >"$HOME/.zshrc"
  printf 'set -g fish_greeting\n' >"$XDG_CONFIG_HOME/fish/config.fish"
  printf '$env.config.show_banner = false\n' >"$XDG_CONFIG_HOME/nushell/config.nu"
  : >"$XDG_CONFIG_HOME/nushell/env.nu"
  : >"$XDG_CONFIG_HOME/elvish/rc.elv"
  printf "\$PROMPT = 'xonsh> '\n\$COMPLETIONS_CONFIRM = False\n\$UPDATE_COMPLETIONS_ON_KEYPRESS = False\n\$AUTO_SUGGEST = False\n\$XONSH_SHOW_TRACEBACK = False\n" >"$HOME/.xonshrc"
}

# lab_demo_profiles: fake values only, in the current ENVMGR_HOME.
#   dev       MY_API_URL, API_KEY, GCP_PROJECT and a hosts entry
#   external  MY_API_URL, API_KEY
#   tricky    MY_API_URL, GREETING with quotes, spaces, $ and non-ASCII
lab_demo_profiles() {
  envmgr set dev MY_API_URL http://dev.example.test:3000 &&
    envmgr set dev API_KEY fake-dev-key &&
    envmgr set dev GCP_PROJECT demo-dev &&
    envmgr profile hosts add dev 127.0.0.1 api.dev.example.test &&
    envmgr set external MY_API_URL https://external.example.test &&
    envmgr set external API_KEY fake-external-key &&
    envmgr set tricky MY_API_URL http://tricky.example.test &&
    envmgr set tricky GREETING "$LAB_TRICKY"
}
LAB_TRICKY='hi there '\''single'\'' "double" $HOME `x` ; & | café'

[ "${LAB_NO_TEST:-}" = 1 ] && return 0

# ---------------------------------------------------------------- test files

LAB_NAME=$(basename "${BASH_SOURCE[1]:-$0}" .sh)
LAB_TMP=$(mktemp -d "/tmp/lab-$LAB_NAME.XXXXXX")
LAB_TSV=$LAB_RESULTS/$LAB_NAME.tsv
LAB_SOCK=lab-$LAB_NAME-$$
LAB_SESSION=
LAB_TIMEOUT_SHORT=${LAB_TIMEOUT_SHORT:-15}
LAB_FAILS=0
mkdir -p "$LAB_RESULTS"
: >"$LAB_TSV"

lab_sandbox "$LAB_TMP"
export SHELL=/bin/bash
cd "$HOME" || exit 1

_lab_record() { # STATUS NAME DETAIL
  local d=${3:-}
  d=${d//$'\t'/ }
  d=${d//$'\n'/\\n}
  printf '%s\t%s\t%s\n' "$1" "$2" "$d" >>"$LAB_TSV"
  printf '%s %s: %s%s\n' "$1" "$LAB_NAME" "$2" "${d:+ ($d)}"
}
pass() { _lab_record PASS "$1"; }
skip() { _lab_record SKIP "$1" "${2:-}"; }
fail() {
  LAB_FAILS=$((LAB_FAILS + 1))
  _lab_record FAIL "$1" "${2:-}"
  if [ -n "$LAB_SESSION" ]; then
    { echo "---- $1"; sh_capture | sed -e :a -e '/^\n*$/{$d;N;ba' -e '}' | tail -n 40; } >>"$LAB_RESULTS/$LAB_NAME.screen.txt"
  fi
}

_lab_exit() {
  local code=$?
  # A script that dies half way must not look like a pass.
  [ "$code" = 0 ] || _lab_record FAIL "script" "exited with code $code"
  _lab_tmux kill-server 2>/dev/null
  rm -rf -- "$LAB_TMP"
  # The results, not the exit code, say whether checks failed.
  exit "$code"
}
trap _lab_exit EXIT

_lab_tmux() { command tmux -L "$LAB_SOCK" -f "$LAB_DIR/tmux.conf" "$@"; }

# sh_start COMMAND [ARGS...]: start it in a new tmux session of this file's own
# server, with the current exported environment, and wait until it has drawn
# something and gone quiet. The session becomes the current one.
sh_start() {
  [ -z "$LAB_SESSION" ] || sh_stop
  LAB_SESSION=s$RANDOM$RANDOM
  # "env" first: tmux runs a command of several words without a shell.
  local -a env_args=()
  local v
  for v in $(compgen -e); do
    case $v in TMUX | TMUX_PANE | _) ;; *) env_args+=("$v=${!v}") ;; esac
  done
  _lab_tmux new-session -d -s "$LAB_SESSION" -x 250 -y 50 -c "$PWD" env -i "${env_args[@]}" "$@" || return 1
  sh_settle
}

# sh_start_shell NAME [ARGS...]: sh_start with the command of LAB_SHELLS, then
# wait until it runs commands (sh_ready).
sh_start_shell() {
  local -a cmd
  read -ra cmd <<<"$(lab_shell_cmd "$1")"
  [ ${#cmd[@]} -gt 0 ] || { echo "unknown shell: $1" >&2; return 1; }
  shift
  sh_start "${cmd[@]}" "$@" && sh_ready
}

# sh_settle [SECONDS]: wait until the screen is non-empty and unchanged for a
# second (or the program ended). Returns 0 either way after the timeout.
sh_settle() {
  local end=$((SECONDS + ${1:-$LAB_TIMEOUT_SHORT})) last= now same=0
  while [ "$SECONDS" -lt "$end" ]; do
    now=$(sh_capture)
    if [ -n "${now//[$'\n ']/}" ] && [ "$now" = "$last" ]; then
      same=$((same + 1))
      [ "$same" -lt 5 ] || return 0
    else
      same=0
    fi
    last=$now
    sleep 0.2
  done
  return 0
}

sh_type() { _lab_tmux send-keys -t "$LAB_SESSION:" -l -- "$1"; }
sh_key() { _lab_tmux send-keys -t "$LAB_SESSION:" "$@"; }

# sh_send LINE: type the line, then Enter (a short pause between them: line
# editors that redraw, such as xonsh and PSReadLine, may otherwise take the
# Enter as part of a paste).
sh_send() {
  sh_type "$1" && sleep 0.15 && sh_key Enter
}

# sh_capture: scrollback and screen as plain text, wrapped lines joined.
sh_capture() { _lab_tmux capture-pane -p -J -S - -t "$LAB_SESSION:" 2>/dev/null; }

# sh_wait ERE [SECONDS]: wait until a line of sh_capture matches. A pattern
# that also matches the typed command matches at once; use markers.
sh_wait() {
  local end=$((SECONDS + ${2:-$LAB_TIMEOUT_SHORT}))
  while :; do
    sh_capture | grep -qE -- "$1" && return 0
    [ "$SECONDS" -lt "$end" ] || return 1
    sleep 0.2
  done
}

_lab_id() { echo "m$RANDOM$RANDOM"; }

# sh_sync [SECONDS]: wait until the shell has run everything sent before.
sh_sync() {
  local id
  id=$(_lab_id)
  sh_send "labmark $id" && sh_wait "@@$id@@" "${1:-$LAB_TIMEOUT_SHORT}"
}

# sh_ready [SECONDS]: sh_sync for a shell that may still be starting (and may
# drop typed-ahead input): the marker is typed again every few seconds.
sh_ready() {
  local end=$((SECONDS + ${1:-60}))
  while [ "$SECONDS" -lt "$end" ]; do
    sh_sync 8 && return 0
    sh_dead && return 1
  done
  return 1
}

# sh_env VAR: print the value a child of the shell sees; "<unset>" when the
# variable does not exist, "<timeout>" (status 1) when the shell did not answer.
sh_env() {
  local id line
  id=$(_lab_id)
  sh_send "labenv $id $1"
  if ! sh_wait "@@$id(=.*@@|!unset@@)"; then
    echo "<timeout>"
    return 1
  fi
  line=$(sh_capture | grep -E -- "@@$id(=.*@@|!unset@@)" | head -n 1)
  case $line in
    *"@@$id!unset@@"*) echo "<unset>" ;;
    *) line=${line#*"@@$id="}; echo "${line%@@*}" ;;
  esac
}

# check_env NAME VAR WANT / check_unset NAME VAR: pass or fail on sh_env.
check_env() {
  local got
  got=$(sh_env "$2")
  if [ "$got" = "$3" ]; then pass "$1"; else fail "$1" "$2: want '$3', got '$got'"; fi
}
check_unset() { check_env "$1" "$2" "<unset>"; }

# sh_dead: the program of the session has ended.
sh_dead() {
  [ "$(_lab_tmux display-message -p -t "$LAB_SESSION:" '#{pane_dead}' 2>/dev/null)" = 1 ]
}

# sh_wait_exit [SECONDS]: wait for the program to end and print its status.
sh_wait_exit() {
  local end=$((SECONDS + ${1:-$LAB_TIMEOUT_SHORT}))
  until sh_dead; do
    [ "$SECONDS" -lt "$end" ] || return 1
    sleep 0.2
  done
  _lab_tmux display-message -p -t "$LAB_SESSION:" '#{pane_dead_status}'
}

sh_stop() {
  [ -z "$LAB_SESSION" ] || _lab_tmux kill-session -t "$LAB_SESSION" 2>/dev/null
  LAB_SESSION=
}

lab_demo_profiles 2>"$LAB_TMP/setup.log" || {
  cat "$LAB_TMP/setup.log" >&2
  fail "demo profiles" "envmgr could not create them"
  exit 1
}
