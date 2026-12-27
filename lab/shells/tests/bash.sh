#!/usr/bin/env bash
# bash: "envmgr shell", use/deactivate/run/set/unset, the prompt hook and
# isolation between two open shells.
#
# This file is also the body of zsh.sh, fish.sh and pwsh.sh: they set SH, source
# lib.sh, redefine the d_* dialect functions and source it. Only what differs
# between shells is in those functions.
if [ -z "${SH:-}" ]; then
  SH=bash
  . "${LAB_DIR:-/opt/lab}/lib.sh"

  HOOK_AS=bash
  RC=$HOME/.bashrc
  d_use() { echo "eval \"\$(envmgr use $1)\""; }
  d_deactivate() { echo 'eval "$(envmgr deactivate)"'; }
  d_follow() { echo 'eval "$(envmgr follow)"'; }
  d_setenv() { echo "export $1='$2'"; }
  d_prepend_path() { echo 'export PATH="/opt/rcbin:$PATH"'; }
  d_status() { echo "labmark \"$1-\$?\""; }
  d_hostile() {
    cat <<'EOF'
export MY_API_URL=hostile API_KEY=hostile GCP_PROJECT=hostile
export GREETING=hostile RC_LOADED=yes
EOF
  }
  d_activates_other() { echo 'eval "$(envmgr use external)"'; }
  d_extra() {
    # A startup file written to break the init code.
    sh_stop
    cp "$RC" "$RC.keep"
    cat >>"$RC" <<'EOF'
set -u
set -o noclobber
alias export=false unset=false rm=false builtin=false
export() { :; }
unset() { :; }
rm() { :; }
EOF
    if sh_start_shell "$SH"; then
      enter dev
      check_env "rc with aliases and functions over export/unset: profile wins" MY_API_URL "$DEV_URL"
      check_unset "rc with aliases and functions: no shadow copy left" ENVMGR_SHELL_SET_MY_API_URL
      leave
    else
      fail "shell starts with a rc that redefines export" "no answer"
    fi
    sh_stop
    cp "$RC.keep" "$RC"
    echo 'readonly MY_API_URL=locked; export MY_API_URL' >>"$RC"
    sh_start_shell "$SH" || { fail "shell starts with a readonly rc"; return; }
    enter dev
    check_env "rc makes a variable readonly: the others are still set" API_KEY fake-dev-key
    local got
    got=$(sh_env MY_API_URL)
    if [ "$got" = "$DEV_URL" ]; then
      pass "rc makes a variable readonly: profile wins"
    elif sh_capture | grep -qiE 'MY_API_URL.*read.?only|read-only variable'; then
      pass "rc makes a variable readonly: the user is warned"
    else
      fail "rc makes a variable readonly: the user is warned" "MY_API_URL='$got' in the profile shell, no message from envmgr"
    fi
    leave
    sh_stop
    cp "$RC.keep" "$RC"
  }
fi

DEV_URL=http://dev.example.test:3000
EXT_URL=https://external.example.test
NASTY_MULTI=$'line one\nline two'
NASTY_EDGE='  padded  '
NASTY_META='!! %PATH% \ \\ \n $(touch pwned) `touch pwned` ${HOME} ~ * ? #x ^ "" '"''"
NASTY_PATHY='/a:/b::/c d'
envmgr set nasty MULTI "$NASTY_MULTI" 2>/dev/null
envmgr set nasty EDGE "$NASTY_EDGE" 2>/dev/null
envmgr set nasty META "$NASTY_META" 2>/dev/null
envmgr set nasty GOPATH "$NASTY_PATHY" 2>/dev/null
envmgr set nasty EQ '-n=a=b;c' 2>/dev/null

export TMPDIR=$LAB_TMP/tmpdir
mkdir -p "$TMPDIR"

# ------------------------------------------------------------- helpers

# mark ID: wait for the @@ID@@ that a typed command prints.
saw() { sh_wait "@@$1@@" "${2:-$LAB_TIMEOUT_SHORT}"; }
# expect NAME ID: pass when @@ID@@ shows up.
expect() { if saw "$2"; then pass "$1"; else fail "$1" "no @@$2@@"; fi; }
# status NAME TAG CODE: the exit status of the last command typed.
status() { sh_send "$(d_status "$2")"; expect "$1" "$2-$3"; }
# says NAME ERE: a message on the screen.
says() { if sh_wait "$2"; then pass "$1"; else fail "$1" "no line matching $2"; fi; }
same() { if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "want '$3', got '$2'"; fi; }
clear_screen() { sh_send 'clear'; sh_sync; _lab_tmux clear-history -t "$LAB_SESSION:"; }
# enter PROFILE: "envmgr shell" for this shell, waiting for the child.
enter() {
  sh_send "envmgr shell $1 --shell $SH"
  sh_wait "envmgr: shell with profile \"$1\"" && sh_settle 5 && sh_ready
}
# leave: exit the current shell and wait for the parent.
leave() { sh_send 'exit'; sh_settle 5; sh_ready; }
snapshot() {
  sh_send "env > \$HOME/env.$1"
  sh_sync
}
envfile() { grep -vE '^(_|SHLVL|OLDPWD|COLUMNS|LINES)=' "$HOME/env.$1" | sort; }
# The files "envmgr shell" must not touch.
disk() { find "$ENVMGR_HOME" "$RC" "$ENVMGR_HOSTS_FILE" -type f -exec sha256sum {} + 2>/dev/null | sort; }

# ------------------------------------------------------------- envmgr shell

cp "$RC" "$RC.plain"
{ d_hostile; } >>"$RC"
cp "$RC" "$RC.hostile"

sh_start_shell "$SH" || { fail "$SH starts"; exit 0; }
pass "$SH starts"
snapshot before
disk >"$LAB_TMP/disk.before"
check_env "parent: startup file loaded" MY_API_URL hostile

if enter dev; then pass "shell dev starts"; else fail "shell dev starts"; fi
check_env "shell: profile wins over the startup file (URL)" MY_API_URL "$DEV_URL"
check_env "shell: profile wins over the startup file (key)" API_KEY fake-dev-key
check_env "shell: normal startup file still loads" RC_LOADED yes
check_env "shell: ENVMGR_PROFILE" ENVMGR_PROFILE dev
check_env "shell: session pinned" ENVMGR_PINNED 1
check_env "shell: startup value kept as backup" ENVMGR_PREV_MY_API_URL hostile
check_unset "shell: no shadow copy left" ENVMGR_SHELL_SET_MY_API_URL
check_unset "shell: no shadow copy of the state left" ENVMGR_SHELL_SET_ENVMGR_PROFILE
same "shell: temporary startup folder removed while the shell runs" "$(ls -A "$TMPDIR" | grep envmgr-shell)" ""
says "shell: note about the hosts entries" 'hosts of profile "dev" .* are not applied'

# Ctrl+C at a prompt and during a command.
sh_key C-c
sleep 0.5
sh_send 'sleep 60'
sleep 1.5
sh_key C-c
if sh_ready 20; then pass "shell: Ctrl+C interrupts the command, not the session"; else fail "shell: Ctrl+C interrupts the command, not the session" "no answer"; fi
check_env "shell: still the profile shell after Ctrl+C" MY_API_URL "$DEV_URL"

# Nested, another profile.
if enter external; then pass "nested shell starts"; else fail "nested shell starts"; fi
check_env "nested: inner profile" MY_API_URL "$EXT_URL"
check_env "nested: inner key" API_KEY fake-external-key
check_env "nested: variable only in the outer profile is the startup file's again" GCP_PROJECT hostile
check_env "nested: inner ENVMGR_PROFILE" ENVMGR_PROFILE external
check_unset "nested: no shadow copy left" ENVMGR_SHELL_SET_MY_API_URL
sh_send "$(d_deactivate)"
check_env "nested: deactivate gives the startup value, not the outer profile's" MY_API_URL hostile
leave
check_env "nested: outer shell intact after exit" MY_API_URL "$DEV_URL"
check_env "nested: outer ENVMGR_PROFILE intact" ENVMGR_PROFILE dev

# Exit code and parent unchanged.
sh_send 'exit 7'
sh_settle 5
status "shell: exit code of the shell is envmgr's" ex 7
snapshot after
same "shell: parent environment identical after exit" "$(diff <(envfile before) <(envfile after) 2>&1)" ""
disk >"$LAB_TMP/disk.after"
same "shell: no selection, profile, startup or hosts file written" "$(diff "$LAB_TMP/disk.before" "$LAB_TMP/disk.after")" ""
same "shell: hosts file untouched" "$(cat "$ENVMGR_HOSTS_FILE")" "127.0.0.1 localhost"
same "shell: nothing left in the temporary folder" "$(ls -A "$TMPDIR" | grep envmgr-shell)" ""

enter dev
sh_send "$(d_deactivate)"
check_env "shell: deactivate inside restores the startup value" MY_API_URL hostile
check_unset "shell: deactivate inside clears ENVMGR_PROFILE" ENVMGR_PROFILE
sh_send "$(d_use external)"
check_env "shell: use inside switches" MY_API_URL "$EXT_URL"
sh_key C-u
sh_key C-d
sh_settle 5
sh_ready
check_env "shell: Ctrl+D leaves, parent unchanged" MY_API_URL hostile
check_unset "shell: Ctrl+D leaves, parent has no profile" ENVMGR_PROFILE

# Mistakes.
clear_screen
sh_send "envmgr shell nope --shell $SH"
says "unknown profile: message" 'profile "nope" not found'
status "unknown profile: exit status 1" np 1
check_unset "unknown profile: no shell, nothing set" ENVMGR_PROFILE
sh_send 'envmgr shell dev --shell nosuchshell'
says "--shell unknown name: message lists the shells" 'unsupported shell "nosuchshell"'
status "--shell unknown name: exit status 1" ns 1
sh_send 'envmgr shell dev --shell cmd'
says "--shell cmd on Linux: message" 'cmd exists only on Windows'
mkdir -p "$LAB_TMP/nopath"
clear_screen
sh_send "env PATH=$LAB_TMP/nopath /usr/local/bin/envmgr shell dev --shell $SH"
says "--shell of a shell that is not installed: message" "$SH not found on PATH"
status "--shell of a shell that is not installed: exit status 1" mi 1
check_unset "missing shell: nothing set" ENVMGR_PROFILE
clear_screen
sh_send 'envmgr shell'
says "shell without a profile: message" 'accepts 1 arg'
sh_send 'envmgr shell dev external'
status "shell with two profiles is refused" tw 1

# Without --shell the shell of $SHELL starts.
sh_send "$(d_setenv SHELL "$(command -v "$SH")")"
clear_screen
sh_send 'envmgr shell external'
if [ "$SH" = pwsh ]; then
  says "SHELL=pwsh without --shell: refused, names --shell" 'choose one with --shell'
else
  sh_wait 'envmgr: shell with profile "external"'
  sh_settle 5
  sh_ready
  check_env "no --shell: the profile shell starts" ENVMGR_PROFILE external
  sh_send 'sh -c '\''labmark "par-$(cat /proc/$PPID/comm)"'\'''
  expect "no --shell: it is \$SHELL ($SH)" "par-$SH"
  leave
fi

# ------------------------------------------------------- values survive exactly

enter tricky
check_env "shell tricky: GREETING exact" GREETING "$LAB_TRICKY"
leave
enter nasty
check_env "shell nasty: newline" MULTI 'line one\nline two'
check_env "shell nasty: leading and trailing spaces" EDGE "$NASTY_EDGE"
check_env "shell nasty: metacharacters" META "$NASTY_META"
check_env "shell nasty: colon value of a *PATH name" GOPATH "$NASTY_PATHY"
check_env "shell nasty: leading dash, = and ;" EQ '-n=a=b;c'
leave
sh_send "$(d_use nasty)"
check_env "use nasty: newline" MULTI 'line one\nline two'
check_env "use nasty: leading and trailing spaces" EDGE "$NASTY_EDGE"
check_env "use nasty: metacharacters" META "$NASTY_META"
check_env "use nasty: colon value of a *PATH name" GOPATH "$NASTY_PATHY"
check_env "use nasty: leading dash, = and ;" EQ '-n=a=b;c'
sh_send "$(d_deactivate)"
check_unset "use nasty: deactivate removes" META
same "no value was executed as code" "$(find "$HOME" -name pwned)" ""

# A profile that changes PATH.
envmgr set pathp PATH "/opt/lab/bin:/opt/extra:/usr/local/bin:/usr/bin:/bin" 2>/dev/null
sh_send 'labmark "p0-$(printenv PATH)"'
sh_sync
P0=$(printenv PATH)
enter pathp
check_env "shell: a profile's PATH" PATH /opt/lab/bin:/opt/extra:/usr/local/bin:/usr/bin:/bin
sh_send "$(d_deactivate)"
got=$(sh_env PATH)
case $got in *extra*) fail "shell: deactivate restores PATH" "$got" ;; *bin*) pass "shell: deactivate restores PATH" ;; *) fail "shell: deactivate restores PATH" "$got" ;; esac
leave

# A startup file that prepends to PATH, the most common line in one. After
# "deactivate" nothing of the profile's PATH may be left.
d_prepend_path >>"$RC"
sh_start_shell "$SH" || fail "shell with a PATH line starts"
PARENT_PATH=$(sh_env PATH)
enter pathp
got=$(sh_env PATH)
case $got in
  */opt/extra*) pass "PATH line in the startup file: the profile's PATH is there" ;;
  *) fail "PATH line in the startup file: the profile's PATH is there" "$got" ;;
esac
sh_send "$(d_deactivate)"
got=$(sh_env PATH)
case $got in
  */opt/extra*) fail "PATH line in the startup file: deactivate removes the profile's PATH" "$got" ;;
  */opt/rcbin*) pass "PATH line in the startup file: deactivate removes the profile's PATH" ;;
  *) fail "PATH line in the startup file: deactivate removes the profile's PATH" "$got" ;;
esac
same "PATH line in the startup file: deactivate gives the PATH from before the profile" "$got" "$PARENT_PATH"
leave

# The same after switching to another profile inside the shell.
enter pathp
sh_send "$(d_use external)"
got=$(sh_env PATH)
same "PATH line, then use of another profile: PATH from before" "$got" "$PARENT_PATH"
check_env "PATH line, then use: the other profile is active" MY_API_URL "$EXT_URL"
sh_send "$(d_deactivate)"
got=$(sh_env PATH)
same "PATH line, use, deactivate: PATH from before" "$got" "$PARENT_PATH"
leave

# A startup file that sets a variable the parent did not have: the profile
# wins, and deactivate leaves it unset, as it was before the profile.
sh_stop
cp "$RC.hostile" "$RC"
sh_start_shell "$SH" || fail "shell restarts"
envmgr set newvar ONLY_HERE from-profile 2>/dev/null
d_setenv ONLY_HERE from-startup >>"$RC"
enter newvar
check_env "new variable set by the startup file: profile wins" ONLY_HERE from-profile
sh_send "$(d_deactivate)"
check_unset "new variable set by the startup file: deactivate unsets it" ONLY_HERE
leave
check_unset "new variable: parent never had it" ONLY_HERE
sh_stop
cp "$RC.hostile" "$RC"

# ------------------------------------------------------- use / deactivate / run

sh_stop
cp "$RC.plain" "$RC"
export MY_API_URL="orig 'q' \$x"
sh_start_shell "$SH" || { fail "$SH restarts"; exit 0; }
unset MY_API_URL
ORIG="orig 'q' \$x"

sh_send "$(d_use dev)"
check_env "use: set" MY_API_URL "$DEV_URL"
check_env "use: pinned" ENVMGR_PINNED 1
sh_send "$(d_use external)"
check_env "use: switch" MY_API_URL "$EXT_URL"
check_unset "use: switch removes the variable of the previous profile" GCP_PROJECT
sh_send "$(d_use external)"
sh_send "$(d_deactivate)"
check_env "deactivate after switch and repeat: original value back" MY_API_URL "$ORIG"
check_unset "deactivate: added variable removed" API_KEY
check_unset "deactivate: state removed" ENVMGR_PROFILE
check_unset "deactivate: pin removed" ENVMGR_PINNED
check_unset "deactivate: backup removed" ENVMGR_PREV_MY_API_URL
sh_send "$(d_deactivate)"
status "deactivate with nothing active is harmless" da 0
check_env "deactivate twice: value unchanged" MY_API_URL "$ORIG"

sh_send "$(d_use nope2)"
says "use unknown profile: message" 'profile "nope2" not found'
check_env "use unknown profile: nothing changed" MY_API_URL "$ORIG"
sh_send 'envmgr use dev'
check_env "use without evaluating changes nothing" MY_API_URL "$ORIG"
sh_send 'envmgr use'
says "use without a profile: message" 'accepts 1 arg'

sh_send "$(d_use dev)"
sh_send 'labmark "cur-$(envmgr current)"'
expect "current: the active profile" cur-dev
sh_send 'envmgr current --status'
says "current --status: pinned" '^\(pinned\)'
clear_screen
sh_send 'envmgr list'
says "list marks the active profile" '^\* dev'
sh_send "envmgr set dev EXTRA 'a value with spaces'"
says "set on the active profile: says how to apply" 'envmgr use dev.*again|again to apply'
check_unset "set does not change the shell by itself" EXTRA
sh_send "$(d_use dev)"
check_env "set, then use: new variable" EXTRA "a value with spaces"
sh_send 'envmgr unset dev EXTRA'
sh_send "$(d_use dev)"
check_unset "unset, then use: variable gone" EXTRA
clear_screen
sh_send 'envmgr unset dev NEVER_SET'
says "unset of a missing variable: notice" 'NEVER_SET is not set'
sh_send 'envmgr unset nope3 X'
status "unset in an unknown profile fails" un 1
sh_send 'envmgr set dev BAD-NAME x'
says "set with a bad name: message" 'invalid variable name'
sh_send 'envmgr set dev ENVMGR_PROFILE x'
says "set of a reserved name: message" 'reserved ENVMGR_ prefix'
sh_send 'envmgr set dev ONLYNAME'
says "set without a value: message" 'accepts 3 arg'
sh_send "$(d_deactivate)"

sh_send 'envmgr run external -- labenv run1 MY_API_URL'
expect "run: variable in the command" "run1=$EXT_URL"
check_env "run: shell unchanged" MY_API_URL "$ORIG"
sh_send 'envmgr run tricky -- labenv run2 GREETING'
if sh_wait "@@run2=hi there" && [[ $(sh_capture) == *"@@run2=$LAB_TRICKY@@"* ]]; then pass "run: tricky value exact"; else fail "run: tricky value exact"; fi
sh_send "envmgr run dev -- sh -c 'exit 5'"
status "run: exit code propagated" rn 5
clear_screen
sh_send 'envmgr run dev'
says "run without a command: message" 'missing command|requires at least'
sh_send 'envmgr run dev -- nosuchprogram'
status "run of a missing program fails" rm 1

# envmgr shell from a shell with an active profile.
sh_send "$(d_use external)"
enter dev
check_env "shell from an activated shell: new profile" MY_API_URL "$DEV_URL"
sh_send "$(d_deactivate)"
check_env "shell from an activated shell: deactivate gives the original, not the old profile" MY_API_URL "$ORIG"
leave
check_env "shell from an activated shell: parent keeps its profile" MY_API_URL "$EXT_URL"
sh_send "$(d_deactivate)"

# ------------------------------------------------------- isolation

A=$LAB_SESSION
LAB_SESSION=
sh_start_shell "$SH" || fail "second terminal starts"
B=$LAB_SESSION
LAB_SESSION=$A
enter dev
LAB_SESSION=$B
enter external
check_env "isolation: terminal B has its profile" MY_API_URL "$EXT_URL"
check_unset "isolation: B has nothing of A's" GCP_PROJECT
sh_send "$(d_setenv ONLY_B yes)"
LAB_SESSION=$A
check_env "isolation: terminal A has its profile" MY_API_URL "$DEV_URL"
check_env "isolation: A has its key" API_KEY fake-dev-key
check_unset "isolation: B's own variable is not in A" ONLY_B
sh_send "$(d_deactivate)"
check_unset "isolation: A deactivated" ENVMGR_PROFILE
LAB_SESSION=$B
check_env "isolation: deactivate in A leaves B" MY_API_URL "$EXT_URL"
LAB_SESSION=$A
sh_send "$(d_use tricky)"
sh_send 'envmgr set external LATE added'
sh_sync
LAB_SESSION=$B
check_env "isolation: use in A leaves B" MY_API_URL "$EXT_URL"
check_unset "isolation: no hook, a set in A does not reach B" LATE
leave
LAB_SESSION=$A
check_env "isolation: B's exit leaves A" GREETING "$LAB_TRICKY"
leave
check_env "isolation: A's parent is clean" MY_API_URL "$ORIG"
LAB_SESSION=$B
check_unset "isolation: B's parent is clean" MY_API_URL
sh_stop
LAB_SESSION=$A
sh_stop
envmgr unset external LATE 2>/dev/null

# ------------------------------------------------------- prompt hook

cp "$RC.plain" "$RC"
envmgr hook "$HOOK_AS" --install >/dev/null 2>&1 || fail "hook install"
envmgr hook "$HOOK_AS" --install >/dev/null 2>&1
same "hook: installed once after two installs" "$(grep -c '^# >>> envmgr hook >>>' "$RC")" 1
export RC_PLAIN_SUM
RC_PLAIN_SUM=$(sha256sum <"$RC.plain")
export MY_API_URL=$ORIG
sh_start_shell "$SH" || { fail "hooked shell starts"; exit 0; }
unset MY_API_URL
H1=$LAB_SESSION
LAB_SESSION=
sh_start_shell "$SH" || fail "second hooked shell starts"
H2=$LAB_SESSION
LAB_SESSION=$H1
# The hook runs before a prompt; an empty command makes one.
tick() { sh_sync; }

envmgr select dev 2>/dev/null
tick
check_env "hook: select applies to an open shell" MY_API_URL "$DEV_URL"
check_unset "hook: following shell is not pinned" ENVMGR_PINNED
LAB_SESSION=$H2
tick
check_env "hook: select applies to the second open shell" MY_API_URL "$DEV_URL"
LAB_SESSION=$H1
envmgr select external 2>/dev/null
tick
check_env "hook: switching the selection" MY_API_URL "$EXT_URL"
check_unset "hook: switching removes the previous variables" GCP_PROJECT
envmgr set external HOOKNEW fresh 2>/dev/null
tick
check_env "hook: a set on the active profile reaches the shell" HOOKNEW fresh
envmgr unset external HOOKNEW 2>/dev/null
tick
check_unset "hook: an unset reaches the shell" HOOKNEW
envmgr select --none 2>/dev/null
tick
check_env "hook: select --none restores" MY_API_URL "$ORIG"
check_unset "hook: select --none clears the state" ENVMGR_PROFILE
envmgr select nope4 >/dev/null 2>&1 && fail "select of an unknown profile is refused" || pass "select of an unknown profile is refused"

# A pinned shell does not follow; the other one does.
sh_send "$(d_use tricky)"
envmgr select dev 2>/dev/null
tick
check_env "hook: pinned shell does not follow" MY_API_URL http://tricky.example.test
LAB_SESSION=$H2
tick
check_env "hook: the unpinned shell follows meanwhile" MY_API_URL "$DEV_URL"
LAB_SESSION=$H1
sh_send "$(d_follow)"
check_env "hook: follow returns to the selection" MY_API_URL "$DEV_URL"
check_unset "hook: follow clears the pin" ENVMGR_PINNED

# envmgr shell from a hooked, following shell: the child is pinned.
envmgr select external 2>/dev/null
tick
enter dev
tick
check_env "hook + envmgr shell: child keeps its profile over the selection" MY_API_URL "$DEV_URL"
envmgr select tricky 2>/dev/null
tick
check_env "hook + envmgr shell: a later select does not move the child" MY_API_URL "$DEV_URL"
LAB_SESSION=$H2
tick
check_env "hook + envmgr shell: the other terminal follows" MY_API_URL http://tricky.example.test
LAB_SESSION=$H1
envmgr set dev CHILDNEW v1 2>/dev/null
tick
check_env "hook: a pinned shell refreshes its own profile" CHILDNEW v1
envmgr unset dev CHILDNEW 2>/dev/null
leave
tick
check_env "hook + envmgr shell: parent follows again after exit" MY_API_URL http://tricky.example.test

# Deactivate under the hook holds until the next selection change.
sh_send "$(d_deactivate)"
tick
tick
check_env "hook: deactivate is not undone by the next prompt" MY_API_URL "$ORIG"
envmgr select external 2>/dev/null
tick
check_env "hook: the next selection is applied again" MY_API_URL "$EXT_URL"

# The selected profile is deleted.
envmgr set doomed MY_API_URL http://doomed.example.test 2>/dev/null
envmgr select doomed 2>/dev/null
tick
check_env "hook: new profile selected" MY_API_URL http://doomed.example.test
envmgr profile delete doomed >/dev/null 2>&1
envmgr select external 2>/dev/null
tick
check_env "hook: recovers after the profile was deleted" MY_API_URL "$EXT_URL"
clear_screen
sh_send 'false'
status "hook: the status of the last command is kept" st 1
status "hook: status of a success is kept" st0 0

sh_stop
LAB_SESSION=$H2
sh_stop
if [ -n "$(command -v envmgr)" ] && envmgr hook "$HOOK_AS" --uninstall >/dev/null 2>&1; then pass "hook uninstall"; else fail "hook uninstall"; fi
same "hook uninstall: startup file as before" "$(sha256sum <"$RC")" "$RC_PLAIN_SUM"
envmgr select dev 2>/dev/null
sh_start_shell "$SH" || { fail "shell after uninstall starts"; exit 0; }
tick
check_unset "hook uninstall: a new shell does not follow" ENVMGR_PROFILE
envmgr select --none 2>/dev/null

d_extra
