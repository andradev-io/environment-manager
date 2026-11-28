#!/usr/bin/env bash
# Does `show` contact the git remote? Store has an unreachable remote (blackhole IP).
. "$(dirname "$0")/lib.sh"
fpr=$(newgpgkey spike '')
timeout 60 gopass init --crypto gpgcli --storage gitfs "$fpr" </dev/null >/dev/null 2>&1; echo "init rc=$?"
printf 'fake-pw-1\n' | timeout 30 gopass insert -m -f work/api/dev >/dev/null 2>&1
store=$(storepath); echo "store path resolved (literal ~ expanded): ${store#"$SB"/}"
git -C "$store" remote add origin ssh://git@10.255.255.1/nope.git
git -C "$store" config branch.main.remote origin; git -C "$store" config branch.main.merge refs/heads/main
echo "autosync config: core.autosync=$(gopass config core.autosync) autosync.interval=$(gopass config autosync.interval 2>/dev/null)"
T=40
echo "== no terminal (setsid, stdin /dev/null, stdout captured)"
run -- show -o work/api/dev
echo "== stdin is a terminal but stdout is captured (how envmgr would run it for an interactive use)"
runpty "gopass show -o work/api/dev > $SB/cap 2>$SB/err; echo rc=\$? captured=\$(cat $SB/cap)"
echo "== full terminal, default flags (autosync is overdue on a fresh state)"
runpty "gopass show -o work/api/dev"
echo "== full terminal, --nosync"
runpty "gopass show --nosync -o work/api/dev"
echo "== full terminal, autosync disabled through the env config layer"
runpty "GOPASS_CONFIG_COUNT=1 GOPASS_CONFIG_KEY_0=core.autosync GOPASS_CONFIG_VALUE_0=false gopass show -o work/api/dev"
echo "== git processes left behind: $(pgrep -fc 'git.*10.255.255.1' || true)"
