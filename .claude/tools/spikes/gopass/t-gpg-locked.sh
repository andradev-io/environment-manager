#!/usr/bin/env bash
# GPG backend with a passphrase-protected throwaway key (the passphrase is a fake test value).
# Uses the real pinentry-curses, plus a fake "GUI" pinentry that records it was started and waits.
. "$(dirname "$0")/lib.sh"
PASS=spike-test-passphrase
fpr=$(newgpgkey locked "$PASS")
timeout 60 gopass init --crypto gpgcli --storage fs "$fpr" </dev/null >/dev/null 2>&1; echo "init rc=$?"
printf 'fake-locked-secret\n' | timeout 30 gopass insert -m -f a/b >/dev/null 2>&1; echo "insert rc=$?"
file=$(find "$(storepath)" -name 'b.gpg'); echo "secret file found: $([ -f "$file" ] && echo yes || echo no)"
fakepinentry
CURSES=$(command -v pinentry-curses)
S="show --nosync --nofuzzysearch -o a/b"
NP=--pinentry-mode=error

echo "== interactive: stdin/stderr on a terminal, stdout captured, pinentry-curses; passphrase typed"
agent "$CURSES"
ttyrun "gopass $S > $SB/cap" "$PASS"; echo "   captured stdout: $(vis "$SB/cap")"
echo "== same, but gopass stdin=/dev/null (gopass derives GPG_TTY from stdin)"
agent "$CURSES"
ttyrun "gopass $S > $SB/cap </dev/null" "$PASS"
echo "== same terminal, GOPASS_GPG_OPTS=$NP"
agent "$CURSES"
ttyrun "GOPASS_GPG_OPTS=$NP gopass $S > $SB/cap" "$PASS"

echo "== no terminal (setsid, stdin /dev/null), pinentry-curses"
agent "$CURSES"
T=20 run -- $S
echo "== no terminal, GUI-like pinentry, DISPLAY set (desktop session, tray)"
agent "$SB/bin/fake-gui-pinentry"
T=20 run DISPLAY=:0 -- $S; plog
agent "$SB/bin/fake-gui-pinentry"
T=90 run DISPLAY=:0 -- $S; plog; echo "   (gopass gives up on its own after its gpg deadline)"
for opts in "--batch" "$NP" "--pinentry-mode=loopback $NP" "$NP --pinentry-mode=loopback"; do
  agent "$SB/bin/fake-gui-pinentry"
  T=20 run DISPLAY=:0 "GOPASS_GPG_OPTS=$opts" -- $S; plog
done
agent "$SB/bin/fake-gui-pinentry"
T=20 run DISPLAY=:0 PASSWORD_STORE_GPG_OPTS=$NP -- $S; plog
agent "$SB/bin/fake-gui-pinentry"
T=20 run DISPLAY=:0 PASSWORD_STORE_GPG_OPTS=$NP GOPASS_GPG_OPTS=--armor -- $S; plog; echo "   (GOPASS_GPG_OPTS replaces PASSWORD_STORE_GPG_OPTS)"
agent "$SB/bin/fake-gui-pinentry"
echo "pinentry-mode loopback" > "$GNUPGHOME/gpg.conf"
T=20 run DISPLAY=:0 GOPASS_GPG_OPTS=$NP -- $S; plog; echo "   (gpg.conf says pinentry-mode loopback)"
rm -f "$GNUPGHOME/gpg.conf"

echo "== one call already waiting on a pinentry (agent busy), then a second call"
agent "$SB/bin/fake-gui-pinentry"
(DISPLAY=:0 setsid timeout 40 gopass $S </dev/null >/dev/null 2>&1 &) ; sleep 2; plog
T=15 run DISPLAY=:0 GOPASS_GPG_OPTS=$NP -- $S
T=15 run DISPLAY=:0 -- $S
echo "   sandbox gpg-agent processes matched by the cleanup pattern: $(pgrep -fc "gpg-agent --homedir $GNUPGHOME")"

echo "== passphrase already cached in the agent (primed with loopback), never-prompt mode"
agent "$SB/bin/fake-gui-pinentry"
gpg --batch --pinentry-mode loopback --passphrase "$PASS" -d "$file" >/dev/null 2>&1; echo "primed rc=$?"
T=20 run DISPLAY=:0 GOPASS_GPG_OPTS=$NP -- $S; plog
echo "== after the agent forgets it (gpgconf --reload gpg-agent)"
gpgconf --reload gpg-agent
T=20 run DISPLAY=:0 GOPASS_GPG_OPTS=$NP -- $S; plog
echo "== secret key absent"
gpg --batch --yes --delete-secret-keys "$fpr" >/dev/null 2>&1
T=20 run GOPASS_GPG_OPTS=$NP -- $S
echo "== stderr leak check: stderr lines containing the fake secret: $(grep -c fake-locked-secret "$SB/all-stderr")"
