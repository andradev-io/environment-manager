#!/usr/bin/env bash
# age backend: the gopass age keyring (identities file) is protected by a fake test passphrase.
# gopass itself starts the pinentry for age (no gpg-agent involved); it reads the pinentry
# program from gpg-agent.conf, else looks for "pinentry" on PATH, else falls back to a prompt.
. "$(dirname "$0")/lib.sh"
PASS=spike-age-passphrase
SENTINEL=envmgr-never-prompt-$RANDOM$RANDOM
age-keygen -o "$SB/id.txt" 2>/dev/null
id=$(grep '^AGE-SECRET-KEY' "$SB/id.txt"); rcp=$(age-keygen -y "$SB/id.txt")
GOPASS_AGE_PASSWORD=$PASS timeout 30 gopass age identities add "$id" "$rcp" </dev/null >/dev/null 2>&1; echo "identities add rc=$?"
GOPASS_AGE_PASSWORD=$PASS timeout 60 gopass init --crypto age --storage fs "$rcp" </dev/null >/dev/null 2>&1; echo "init rc=$?"
printf 'fake-age-secret\nuser: bob\n' | GOPASS_AGE_PASSWORD=$PASS timeout 30 gopass insert -m -f a/b >/dev/null 2>&1; echo "insert rc=$?"
echo "age.agent-enabled default: $(gopass config age.agent-enabled)"
fakepinentry
# go-pinentry reads only $HOME/.gnupg/gpg-agent.conf (it ignores GNUPGHOME); HOME is the sandbox.
mkdir -p -m700 "$HOME/.gnupg"
conf() { if [ -n "$1" ]; then echo "pinentry-program $1" > "$HOME/.gnupg/gpg-agent.conf"; else rm -f "$HOME/.gnupg/gpg-agent.conf"; fi; rm -f "$SB/pinentry.log"; }
NOPIN=$SB/nopin; mkdir -p "$NOPIN"   # a PATH with only what is needed and no pinentry
for b in gopass setsid timeout sh tty; do ln -s "$(command -v $b)" "$NOPIN/$b"; done
echo "pinentry reachable on the reduced PATH: $(PATH=$NOPIN command -v pinentry || echo none)"
S="show --nosync --nofuzzysearch -o a/b"

echo "== correct GOPASS_AGE_PASSWORD"
run GOPASS_AGE_PASSWORD=$PASS -- $S
echo "== no terminal, pinentry-curses found on PATH"
conf ""
T=20 run -- $S
echo "== no terminal, no pinentry anywhere (CLI fallback)"
conf ""
T=20 run PATH=$NOPIN -- $S
echo "== no terminal, GUI-like pinentry in gpg-agent.conf, DISPLAY set (desktop session, tray)"
conf "$SB/bin/fake-gui-pinentry"
T=20 run DISPLAY=:0 -- $S; plog
for v in "GOPASS_AGE_PASSWORD=$SENTINEL" "GOPASS_AGE_PASSWORD=" "GOPASS_AGE_STDIN_PASSPHRASE=1"; do
  conf "$SB/bin/fake-gui-pinentry"
  T=20 run DISPLAY=:0 "$v" -- $S; plog
done
echo "== interactive: terminal, stdout captured, pinentry-curses; passphrase typed"
conf "$(command -v pinentry-curses)"
ttyrun "gopass $S > $SB/cap 2>$SB/err" "$PASS"; echo "   stdout: $(vis "$SB/cap") stderr: $(head -c 200 "$SB/err")"
conf "$(command -v pinentry-curses)"
ttyrun "GPG_TTY=\$(tty) gopass $S > $SB/cap" "$PASS"; echo "   (with GPG_TTY=\$(tty)) stdout: $(vis "$SB/cap")"
conf ""
ttyrun "PATH=$NOPIN gopass $S > $SB/cap" "$PASS"; echo "   (no pinentry, CLI fallback on the terminal) stdout: $(vis "$SB/cap")"

echo "== age agent enabled (gopass auto-starts it)"
gopass config age.agent-enabled true >/dev/null
conf "$SB/bin/fake-gui-pinentry"
T=20 run DISPLAY=:0 GOPASS_AGE_PASSWORD=$PASS -- $S
echo "   age agent processes left running after that call: $(pgrep -fc 'gopass age agent' || true)"
T=20 run DISPLAY=:0 GOPASS_AGE_PASSWORD=$SENTINEL -- $S; plog; echo "   (sentinel while the agent holds the identities)"
T=20 run DISPLAY=:0 -- $S; plog
timeout 10 gopass age agent lock </dev/null >/dev/null 2>&1; echo "agent lock rc=$?"
T=20 run DISPLAY=:0 GOPASS_AGE_PASSWORD=$SENTINEL -- $S; plog; echo "   (sentinel after the agent was locked)"
conf "$SB/bin/fake-gui-pinentry"
T=20 run DISPLAY=:0 -- $S; plog; echo "   (no sentinel after the agent was locked)"
timeout 10 gopass age agent stop </dev/null >/dev/null 2>&1
echo "== stderr leak check: stderr lines containing the fake secret: $(grep -c fake-age-secret "$SB/all-stderr")"
