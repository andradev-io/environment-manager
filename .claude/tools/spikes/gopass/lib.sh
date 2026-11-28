# Shared helpers for the gopass spike. Sourced by the t-*.sh scripts.
# Everything lives under a mktemp sandbox: HOME, GOPASS_HOMEDIR, XDG_*, GNUPGHOME.
# Only generated throwaway keys and fake secrets are used.

set -u
SB=$(mktemp -d /tmp/gopass-spike.XXXXXX)
export SB
export HOME=$SB/home GOPASS_HOMEDIR=$SB/home
export XDG_CONFIG_HOME=$SB/home/.config XDG_DATA_HOME=$SB/home/.local/share
export XDG_CACHE_HOME=$SB/home/.cache XDG_STATE_HOME=$SB/home/.local/state
# GNUPGHOME must NOT be $HOME/.gnupg: GnuPG treats that as the default homedir and then
# talks to the real per-user agent socket (/run/user/<uid>/gnupg/S.gpg-agent), which on a
# systemd machine is socket-activated with the real ~/.gnupg. A non-default homedir gets
# its own sockets; the check below aborts if they are not specific to the sandbox.
export XDG_RUNTIME_DIR=$SB/run GNUPGHOME=$SB/gnupg
export TERM=${TERM:-xterm} GOPASS_NO_NOTIFY=1 CHECKPOINT_DISABLE=1
# Never let a real clipboard be touched: record copies into the sandbox instead.
mkdir -p "$HOME" "$SB/bin"; mkdir -m700 "$GNUPGHOME" "$XDG_RUNTIME_DIR"
printf '#!/bin/sh\ncat >> %s/clipboard.log; echo >> %s/clipboard.log\n' "$SB" "$SB" > "$SB/bin/fakeclip"
chmod +x "$SB/bin/fakeclip"
export GOPASS_CLIPBOARD_COPY_CMD=$SB/bin/fakeclip GOPASS_CLIPBOARD_CLEAR_CMD=$SB/bin/fakeclip
unset GPG_TTY GOPASS_GPG_OPTS PASSWORD_STORE_GPG_OPTS GOPASS_AGE_PASSWORD GOPASS_DEBUG GOPASS_DEBUG_LOG GOPASS_DEBUG_LOG_SECRETS PASSWORD_STORE_DIR GOPASS_CONFIG DISPLAY WAYLAND_DISPLAY 2>/dev/null
# Sockets must be in the sandbox or in a per-homedir hashed dir (/run/user/<uid>/gnupg/d.<hash>/).
gpgconf --create-socketdir 2>/dev/null
for d in agent-socket dirmngr-socket keyboxd-socket; do
  s=$(gpgconf --list-dirs "$d")
  case "$s" in "$GNUPGHOME"/*|/run/user/*/gnupg/d.*/S.*) ;;
    *) echo "ABORT: gpg $d is $s, not sandbox-specific"; rm -rf "$SB"; exit 1;; esac
done
echo "versions: $(gopass --version | cut -d' ' -f1-2), $(gpg --version | head -1)"
git config --global user.email spike@example.invalid
git config --global user.name spike
git config --global init.defaultBranch main

cleanup() {
  timeout 10 gopass age agent stop </dev/null >/dev/null 2>&1
  timeout 10 gpgconf --kill all 2>/dev/null
  for p in $(pgrep -f "gpg-agent --homedir $GNUPGHOME"); do pkill -KILL -P "$p"; kill -KILL "$p"; done 2>/dev/null
  pkill -f "$SB/bin/" 2>/dev/null
  gpgconf --remove-socketdir 2>/dev/null
  rm -rf "$SB"
}
trap cleanup EXIT

now() { date +%s.%N; }
took() { awk -v a="$1" -v b="$(now)" 'BEGIN{printf "%.1fs", b-a}'; }

# show stdout with newlines made visible, and whether it ends in a newline
vis() { if [ -s "$1" ]; then printf '[%s]' "$(sed -z 's/\n/\\n/g' "$1")"; else printf '[]'; fi; }

# run [env...] -- gopass args : no terminal (setsid, stdin /dev/null, stdout to file)
run() {
  local envs=()
  while [ "$1" != "--" ]; do envs+=("$1"); shift; done; shift
  echo "\$ ${envs[*]:+${envs[*]} }gopass $*"
  local s; s=$(now)
  env "${envs[@]}" setsid timeout ${T:-30} gopass "$@" </dev/null >"$SB/o" 2>"$SB/e"
  local rc=$?
  echo "   rc=$rc time=$(took "$s") stdout=$(vis "$SB/o")"
  [ -s "$SB/e" ] && echo "   stderr=$(head -c 400 "$SB/e" | tr '\n' ' ')"
  cat "$SB/e" >> "$SB/all-stderr"
  return 0
}

# runpty "cmd" : run a shell command line inside a pseudo terminal (script(1))
runpty() {
  echo "\$ [pty] $1"
  local s; s=$(now)
  timeout ${T:-30} script -qec "$1" /dev/null </dev/null >"$SB/o" 2>&1
  local rc=$?
  echo "   rc=$rc time=$(took "$s") pty-output=$(vis "$SB/o" | tr -d '\r' | head -c 600)"
}

# ttyrun "<shell command>" [passphrase] : run inside a pty (stdin/stdout/stderr on a
# terminal unless the command redirects them); report whether a passphrase prompt
# appeared on the terminal, type the passphrase once if given, report rc or a block.
ttyrun() {
  echo "\$ [tty] $1"
  CMD="$1" PW="${2:-}" expect -c '
    set timeout 20; set seen 0
    spawn sh -c "$env(CMD); echo rc=\$?"
    expect {
      -re {[Pp]assphrase|Enter to read} {
        if {!$seen} { puts "\n   >> passphrase prompt shown on the terminal"; set seen 1
          if {$env(PW) ne ""} { sleep 0.5; send -- "$env(PW)\r" } }
        exp_continue }
      -re {rc=([0-9]+)} { puts "\n   >> rc=$expect_out(1,string) prompted=$seen" }
      timeout { puts "\n   >> TIMEOUT: still blocked after 20s, prompted=$seen" }
    }' 2>&1 | grep '>>'
}

# restart the sandbox gpg-agent with a given pinentry program (kills a hung agent too)
agent() {
  echo "pinentry-program $1" > "$GNUPGHOME/gpg-agent.conf"
  gpgconf --kill gpg-agent 2>/dev/null
  for p in $(pgrep -f "gpg-agent --homedir $GNUPGHOME"); do pkill -KILL -P "$p"; kill -KILL "$p"; done 2>/dev/null
  pkill -f "$SB/bin/fake-gui-pinentry" 2>/dev/null; sleep 0.3
  rm -f "$SB/pinentry.log"
}
plog() { echo "   pinentry program started: $( [ -s "$SB/pinentry.log" ] && echo yes || echo no)"; }
# a stand-in for a GUI pinentry: records that it was started, then waits like a dialog nobody answers
fakepinentry() {
  printf '#!/bin/sh\necho "started DISPLAY=$DISPLAY" >> %s/pinentry.log\nsleep 120\n' "$SB" > "$SB/bin/fake-gui-pinentry"
  chmod +x "$SB/bin/fake-gui-pinentry"
}

newgpgkey() { # newgpgkey <name> <passphrase or empty>
  gpg --batch --pinentry-mode loopback --passphrase "$2" --quick-gen-key "$1 <$1@example.invalid>" default default never >/dev/null 2>&1
  gpg --list-keys --with-colons "$1@example.invalid" | awk -F: '/^fpr/{print $10; exit}'
}

storepath() { local p; p=$(gopass config mounts.path 2>/dev/null); echo "${p/#\~/$HOME}"; }
