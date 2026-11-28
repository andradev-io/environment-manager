#!/usr/bin/env bash
# Output format, exit codes, names, folders, fuzzy search, env vars, mounts.
# GPG backend with an unprotected throwaway key.
. "$(dirname "$0")/lib.sh"
gopass --version
fpr=$(newgpgkey spike '')
timeout 60 gopass init --crypto gpgcli --storage gitfs "$fpr" </dev/null >/dev/null 2>&1; echo "init rc=$?"
ins() { printf "$2" | timeout 30 gopass insert -m -f -- "$1" >/dev/null 2>&1 || echo "insert $1 failed rc=$?"; }
ins work/api/dev    'fake-pw-1\nusername: alice\nurl: https://x.invalid\n'
ins work/yaml       'fake-pw-2\n---\nport: 5432\nnested:\n  a: 1\ncert: |\n  line1\n  line2\n'
ins work/body       'fake-pw-3\nfree text line\nsecond: with colon\n'
ins work/nopw       '\nonly: key\n'
ins work/spaces     'pw with  spaces  \n'
ins 'work/with space'  'fake-pw-space\n'
ins 'work/ünï/κλειδί'  'fake-pw-unicode\n'
ins '-dash'         'fake-pw-dash\n'
ins work/both       'fake-pw-both\n'
ins work/both/child 'fake-pw-child\n'
ins work/ref        'gopass://work/api/dev\n'
printf '' | timeout 30 gopass insert -m -f work/empty >/dev/null 2>&1

echo "== password and fields (no terminal)"
run -- show -o work/api/dev
run -- show --nosync --nofuzzysearch -o work/api/dev
run -- show work/api/dev username
run -- show -o work/api/dev username
run -- show work/api/dev nokey
run -- show work/yaml port
run -- show work/yaml nested
run -- show work/yaml cert
run -- show -o work/body
run -- show work/body
run -- show work/body second
run -- show -o work/nopw
run -- show -o work/empty
run -- show -o work/spaces
run -- show -o work/ref
run -- show work/api/dev
run -- show -n work/api/dev
run -- show -o work/missing
run -- show -o 'work/with space'
run -- show -o 'work/ünï/κλειδί'
run -- show -o -dash
run -- show -o -- -dash
run -- show -o work/both
echo "== folders"
run -- show -o work/api
run -- show --nofuzzysearch -o work
run -- show -o work/api/
run -- ls --flat
run -- ls --flat work/api
run -- show -o ''
echo "== same lookups inside a pseudo terminal (fuzzy search / alias only run on a terminal)"
runpty "gopass show -o api"
runpty "gopass show -o dev"
runpty "gopass show --nofuzzysearch -o dev"
runpty "gopass show -o dev > $SB/cap; echo captured=\$(cat $SB/cap)"
echo "== stderr leak check (all runs above, default env): stderr lines containing a fake secret value"
grep -c 'fake-pw' "$SB/all-stderr" || true
echo "== env vars and config that change behaviour"
run GOPASS_DEBUG=1 -- show -o work/api/dev
grep -c fake-pw-1 "$SB/e" | sed 's/^/   stderr lines containing the secret: /'
run GOPASS_DEBUG=1 GOPASS_DEBUG_LOG_SECRETS=1 -- show -o work/api/dev
grep -c fake-pw-1 "$SB/e" | sed 's/^/   stderr lines containing the secret: /'
run GOPASS_DEBUG_LOG=$SB/debug.log GOPASS_DEBUG_LOG_SECRETS=1 -- show -o work/api/dev
echo "   debug.log lines containing the secret: $(grep -c fake-pw-1 "$SB/debug.log" 2>/dev/null)"
gopass config show.safecontent true >/dev/null
run -- show -o work/api/dev
run -- show work/api/dev username
run -- show work/api/dev
gopass config show.safecontent false >/dev/null
gopass config show.autoclip true >/dev/null
run -- show -o work/api/dev
echo "   fake clipboard: $(cat "$SB/clipboard.log" 2>/dev/null | tr '\n' ' ')"; rm -f "$SB/clipboard.log"
run GOPASS_CONFIG_COUNT=1 GOPASS_CONFIG_KEY_0=show.autoclip GOPASS_CONFIG_VALUE_0=false -- show -o work/api/dev
echo "   fake clipboard after env override: $(cat "$SB/clipboard.log" 2>/dev/null | tr '\n' ' ')"; rm -f "$SB/clipboard.log"
run -- show --alsoclip=false -o work/api/dev
echo "   fake clipboard after --alsoclip=false: $(cat "$SB/clipboard.log" 2>/dev/null | tr '\n' ' ')"; rm -f "$SB/clipboard.log"
gopass config show.autoclip false >/dev/null
gopass config core.follow-references true >/dev/null
run -- show -o work/ref
gopass config core.follow-references false >/dev/null
gopass config show.password true >/dev/null
run -- show work/api/dev
run -- show work/api/dev username
gopass config show.password false >/dev/null
run GOPASS_HOMEDIR=$SB/nowhere -- show -o work/api/dev
run PASSWORD_STORE_DIR=$SB/nowhere -- show -o work/api/dev
echo "== mounted substore"
fpr2=$(newgpgkey sub '')
timeout 60 gopass init --crypto gpgcli --storage fs --store sub --path "$SB/substore" "$fpr2" </dev/null >/dev/null 2>&1; echo "mount init rc=$?"
ins sub/x 'fake-pw-sub\n'
run -- show -o sub/x
run -- ls --flat
