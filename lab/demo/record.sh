#!/usr/bin/env bash
# Records the demo videos from a real lab: terminals with VHS, browser screens with Playwright, joined with ffmpeg.
# Linux or WSL, from anywhere. Needs vhs (with ttyd and a Chromium), ffmpeg, a compose tool and the JetBrains Mono
# font; VHS, FFMPEG, FONT and FONTCONFIG_FILE name them when they are not on PATH.
#   lab/demo/record.sh [--lang en|pt|all] [--video main|config-server|all] [--keep]
# Default: all four videos. --keep leaves the last demo stack running. Each video starts from an empty stack.
set -euo pipefail
cd "$(dirname "$0")/../.."

langs=all videos=all keep=
while [ $# -gt 0 ]; do
  case $1 in
    --lang) langs=$2; shift 2 ;;
    --video) videos=$2; shift 2 ;;
    --keep) keep=1; shift ;;
    *) echo "usage: $0 [--lang en|pt|all] [--video main|config-server|all] [--keep]" >&2; exit 2 ;;
  esac
done
case $langs in all) langs='en pt' ;; en | pt) ;; *) echo "unknown language: $langs" >&2; exit 2 ;; esac
case $videos in all) videos='main config-server' ;; main | config-server) ;; *) echo "unknown video: $videos" >&2; exit 2 ;; esac

source lab/demo/lib.sh

VHS=${VHS:-vhs} FFMPEG=${FFMPEG:-ffmpeg} FONT=${FONT:-$(fc-match -f '%{file}' 'JetBrains Mono')}
[ "$(id -u)" = 0 ] && export VHS_NO_SANDBOX=true
# Typed comments may have accents.
export FONT FFMPEG LANG=C.UTF-8 LC_ALL=C.UTF-8

podman_or_docker() { if command -v podman >/dev/null; then podman "$@"; else docker "$@"; fi; }
engine=$(command -v podman >/dev/null && echo podman || echo docker)

# A second take must start empty, and "down -v" can leave the volumes behind.
down() {
  compose down -v >/dev/null 2>&1 || true
  local v
  for v in admin share config config-data server-data user-home; do
    podman_or_docker volume rm -f ${PROJECT}_$v >/dev/null 2>&1 || true
  done
}
[ -n "$keep" ] || trap down EXIT

wait_for() { for _ in $(seq 1 90); do "$@" >/dev/null 2>&1 && return 0; sleep 2; done; echo "timed out: $*" >&2; exit 1; }

# say TEXT: a tape line that types a comment.
say() { printf 'Type "# %s" Enter\n' "$1"; }

# tape NAME PROMPT ENTER-COMMAND <<< commands: records one terminal scene to $out/NAME.mp4.
tape() {
  local name=$1 prompt=$2 enter=$3 file=$out/$1.tape
  {
    echo "Output $out/$name.mp4"
    cat <<EOF
Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 18
Set Width 1280
Set Height 640
Set Padding 24
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms
Hide
EOF
    [ -z "$enter" ] || printf 'Type `%s` Enter\nSleep 2s\n' "$enter"
    printf 'Type `export PS1="%s "; clear` Enter\nSleep 1s\nShow\n' "$prompt"
    cat
    echo "Sleep 2s"
  } >"$file"
  echo "== terminal: $name"
  "$VHS" "$file" >"$out/$name.log" 2>&1 || { tail -n 20 "$out/$name.log" >&2; exit 1; }
}

browser() {
  echo "== browser: $1"
  podman_or_docker run --rm --network ${PROJECT}_default \
    -v ${PROJECT}_admin:/lab/admin:ro -v ${PROJECT}_share:/lab/share:ro -v ${PROJECT}_server-data:/data:ro \
    -v "$PWD/lab/demo/browser:/e2e/demo:ro" -v "$PWD/$out/browser:/e2e/results" --entrypoint bash envmgr-lab-e2e:local -c \
    "cp demo/demo.spec.ts specs/zz-demo.spec.ts && npx playwright test zz-demo --grep '$1' --reporter=line --output=/tmp/artifacts" \
    </dev/null >"$out/browser-$1.log" 2>&1 || { tail -n 30 "$out/browser-$1.log" >&2; exit 1; }
}

# A shell in one of the containers, as typed in a tape.
enter() { echo "$engine exec -it -e LANG=C.UTF-8 -e LC_ALL=C.UTF-8 $1 bash"; }

# A fresh stack with the config server, the server and the user machine.
start() {
  down
  compose build >$out/build.log 2>&1
  compose up -d setup config-server-api config-server-web config-tls >$out/up.log 2>&1
  wait_for $engine exec ${PROJECT}_setup_1 test -s /lab/share/config-api-key
}

record_main() {
  local server=${PROJECT}_server_1 user=${PROJECT}_user_1 password code
  start
  password=$($engine exec ${PROJECT}_setup_1 cat /lab/admin/panel-password)

  # The panel's admin account, typed by hand before the server starts. The QR code and recovery codes are not shown.
  {
    say "$C_admin"
    cat <<EOF
Sleep 1s
Type "envmgr parent admin init --username admin" Enter
Sleep 2s
Type "$password"
Enter
Sleep 2s
Type "$password"
Sleep 1s
Hide
Enter
Sleep 4s
Type "clear" Enter
Sleep 1s
Show
EOF
    say "$C_admin_done"
    echo "Sleep 2s"
  } | tape 1-admin 'root@server:~#' \
    "$engine run -it --rm --hostname server -e LANG=C.UTF-8 -e LC_ALL=C.UTF-8 -e ENVMGR_HOME=/data -v ${PROJECT}_server-data:/data --entrypoint bash envmgr-lab-server:local"

  cat >$out/shim.sh <<EOF
docker() { shift; $COMPOSE -p $PROJECT "\$@" >/dev/null 2>&1; }
EOF
  tape 2-up 'you@host:~/environment-manager$' "cd $PWD && source lab/demo/lib.sh && source $out/shim.sh" <<EOF
Type "docker compose up -d server user" Enter
Sleep 12s
Type "$engine ps --filter name=${PROJECT}_server --filter name=${PROJECT}_user --format 'table {{.Names}}    {{.Status}}'" Enter
Sleep 4s
EOF
  wait_for $engine exec $server test -f /tmp/lab-ready
  wait_for $engine exec $user test -f /tmp/lab-ready

  # A profile the laptop already has, so the panel sees it from the first inventory.
  $engine exec $user envmgr set local MY_API_URL http://localhost:3000 >>$out/up.log 2>&1
  # The lab leaves an unused invite on start; the video creates its own.
  $engine exec $server envmgr parent cancel laptop >>$out/up.log 2>&1 || true
  {
    say "$C_invite"
    cat <<'EOF'
Type "envmgr parent invite --name laptop --allow-hosts --addr-public server:7777 | tee /tmp/invite" Enter
Sleep 4s
EOF
  } | tape 3-invite 'root@server:~#' "$(enter $server)"
  code=$($engine exec $server awk '$1 == "envmgr" && $2 == "join" { print $3 }' /tmp/invite)
  [ -n "$code" ] || { echo "no join code in the invite output" >&2; exit 1; }

  {
    say "$C_join"
    cat <<EOF
Type "envmgr join $code --no-run" Enter
Sleep 5s
Type "envmgr agent status" Enter
Sleep 3s
EOF
  } | tape 4-join 'dev@laptop:~$' "$(enter $user)"
  sleep 5
  browser machines

  {
    say "$C_profile"
    cat <<'EOF'
Type "envmgr set dev MY_API_URL https://api.dev.example.invalid" Enter
Sleep 2s
Type `eval "$(envmgr use dev)"; echo "$MY_API_URL"` Enter
Sleep 3s
Type `eval "$(envmgr deactivate)"; echo "MY_API_URL=$MY_API_URL"` Enter
Sleep 3s
EOF
  } | tape 5-profile 'dev@laptop:~$' "$(enter $user)"

  # A gopass store with a new key for this throwaway machine, made off screen.
  $engine exec -e LAB_GOPASS_EMAIL=lab@example.invalid $user lab-provision >$out/gopass.log 2>&1
  {
    say "$C_gopass"
    cat <<'EOF'
Type "echo demo-token-123 | gopass insert -f lab/api-key" Enter
Sleep 3s
Type "envmgr secrets ref dev API_KEY lab/api-key" Enter
Sleep 3s
Type "envmgr profile show dev" Enter
Sleep 3s
Type `eval "$(envmgr use dev)"; echo "$API_KEY"` Enter
Sleep 3s
EOF
  } | tape 6-gopass 'dev@laptop:~$' "$(enter $user)"
  browser push

  {
    say "$C_synced"
    cat <<'EOF'
Type "envmgr profile show local --reveal" Enter
Sleep 5s
EOF
  } | tape 7-synced 'dev@laptop:~$' "$(enter $user)"
}

# The config server integration on its own: it needs the laptop, not an enrollment with the server.
record_config_server() {
  local user=${PROJECT}_user_1
  start
  compose up -d server user >>$out/up.log 2>&1
  wait_for $engine exec $user test -f /tmp/lab-ready

  {
    say "$C_context1"
    echo "Sleep 1s"
    say "$C_context2"
    cat <<'EOF'
Type "envmgr list" Enter
Sleep 2s
Type `echo "MY_API_URL=$MY_API_URL"` Enter
Sleep 3s
EOF
  } | tape 1-context 'dev@laptop:~$' "$(enter $user)"
  browser config

  {
    say "$C_use"
    cat <<'EOF'
Type "envmgr config login demo-app/dev < /lab/share/config-api-key" Enter
Sleep 2s
Type "envmgr profile add dev --from-config demo-app/dev" Enter
Sleep 3s
Type `eval "$(envmgr use dev)"` Enter
Sleep 2s
Type `echo "$MY_API_URL  search=$FEATURE_SEARCH"` Enter
Sleep 3s
EOF
  } | tape 2-use 'dev@laptop:~$' "$(enter $user)"
}

for lang in $langs; do
  source lab/demo/lang/$lang.sh
  for video in $videos; do
    # VHS output paths must be relative.
    out=lab/demo/out/$lang/$video
    echo "=== $video ($lang)"
    rm -rf $out
    mkdir -p $out/browser
    record_${video//-/_}
    lab/demo/compose-video.sh $lang $video
  done
done
