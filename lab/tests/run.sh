#!/usr/bin/env bash
# Runs the lab test suite (lab/TEST-PLAN.md) against a stack of its own, so a lab you use by hand is not touched.
#
#   bash lab/tests/run.sh               fresh stack, shell and browser tests, then remove it
#   bash lab/tests/run.sh shell browser only these stages (stages: shell, browser, destructive)
#   --keep      leave the test stack running      --reuse   use the stack left by --keep
#   --no-build  do not rebuild the images         --go      also run go vet and go test on this machine
#   --gopass    also run the gopass section       --packages  also install real packages in the user machine
#   --config-changes  also run 3.11-3.14 (edit the config server's files and keys; not run yet)
#
# COMPOSE chooses the compose command (default: "docker compose", else "podman-compose").
# Exit code: 0 when nothing failed. The log is in lab/tests/results/.
set -uo pipefail
cd "$(dirname "$0")/../.."

keep=0 reuse=0 build=1 go=0 stages=()
export LAB_TEST_GOPASS=0 LAB_TEST_PACKAGES=0 LAB_TEST_CONFIG_CHANGES=0
for a in "$@"; do
  case $a in
    --keep) keep=1 ;;
    --reuse) reuse=1 keep=1 ;;
    --no-build) build=0 ;;
    --go) go=1 ;;
    --gopass) LAB_TEST_GOPASS=1 ;;
    --packages) LAB_TEST_PACKAGES=1 ;;
    --config-changes) LAB_TEST_CONFIG_CHANGES=1 ;;
    shell | browser | destructive) stages+=("$a") ;;
    *) sed -n '2,12p' lab/tests/run.sh >&2; exit 2 ;;
  esac
done
[ ${#stages[@]} -gt 0 ] || stages=(shell browser destructive)
want() { [[ " ${stages[*]} " == *" $1 "* ]]; }

if [ -z "${COMPOSE:-}" ]; then
  if docker compose version >/dev/null 2>&1; then COMPOSE="docker compose"; else COMPOSE=podman-compose; fi
fi
# A project, ports and settings of its own: nothing from your shell or .env reaches the test machines.
export LAB_PANEL_PORT=${LAB_TEST_PANEL_PORT:-7781} LAB_CONFIG_PORT=${LAB_TEST_CONFIG_PORT:-8091} LAB_AUTO_JOIN=1
export LAB_DOTFILES= LAB_DOTFILES_DIR= LAB_GOPASS_EMAIL= LAB_GOPASS_NAME= LAB_GOPASS_STORE= \
  LAB_GOPASS_CRYPTO= LAB_GOPASS_PASSPHRASE= LAB_GOPASS_KEY_FILE=
compose() { $COMPOSE -p envmgr-lab-test --profile e2e "$@"; }

mkdir -p lab/tests/results
log=lab/tests/results/$(date +%Y%m%d-%H%M%S).log

source lab/tests/lib.sh
# u/s run a script in the user machine / on the server and print its output; ud/sd leave it running.
in_box() { compose exec -T "$1" bash -c "$2" </dev/null; }
u() { in_box user "$1"; }
s() { in_box server "$1"; }
# Not "compose exec -d": podman-compose 1.6 does not detach with it.
ud() { in_box user "setsid nohup bash -c $(printf %q "$1") >/dev/null 2>&1 </dev/null &"; }
sd() { in_box server "setsid nohup bash -c $(printf %q "$1") >/dev/null 2>&1 </dev/null &"; }
# A file of cases, piped into the user machine together with the helpers.
user_file() {
  cat lab/tests/lib.sh "$1" | compose exec -T -e LAB_TEST_PACKAGES=$LAB_TEST_PACKAGES user \
    bash -c 'cat >/tmp/e2e.sh && bash /tmp/e2e.sh </dev/null; rm -f /tmp/e2e.sh'
}

down() { compose down -v >/dev/null 2>&1; }

main() {
  if [ $go = 1 ]; then
    t_go() { go vet -buildvcs=false ./... && go test -buildvcs=false ./...; }
    t 0.1 t_go "go vet and go test"
  fi
  if [ $reuse = 0 ]; then
    down
    if [ $build = 1 ]; then
      compose build >"$log.build" 2>&1 || { echo "not ok 0.2 image build (see $log.build)"; return; }
    fi
    compose up -d setup config-server-api config-server-web config-tls server user >"$log.up" 2>&1
  fi
  if ! within 180 u 'test -f /tmp/lab-ready'; then
    echo "not ok 0.2 the stack did not become ready"
    compose logs 2>&1 | tail -n 40 | sed 's/^/#   /'
    return
  fi
  echo "ok 0.2 stack ready"
  t_check_user() { u lab-check; }
  t_check_server() { s lab-check; }
  t_bound() { has "$(u 'envmgr version; envmgr agent status')" server:7777; }
  t 0.3u t_check_user "lab-check on the user machine"
  t 0.3s t_check_server "lab-check on the server"
  t 0.4 t_bound "version and binding"

  if want shell; then
    for f in lab/tests/user/*.sh; do
      if [[ $f == *5-secrets.sh && $LAB_TEST_GOPASS != 1 ]]; then
        skip 5 "gopass: opt in with --gopass"
        continue
      fi
      user_file "$f"
    done
    t_offline() {
      u 'export ENVMGR_HOME=$HOME/lab/offline; envmgr config login demo-app/dev </lab/share/config-api-key && envmgr profile add off --from-config demo-app/dev'
      compose stop config-server-api
      out=$(u 'ENVMGR_HOME=$HOME/lab/offline envmgr run off -- printenv APP_NAME 2>&1') || true
      compose start config-server-api
      # The web UI's nginx looks its API up once; the API can come back with another address.
      compose restart config-server-web
      within 60 u 'curl -fsS -o /dev/null -H "X-Api-Key: $(cat /lab/share/config-api-key)" "$ENVMGR_CONFIG_URL/config/demo-app/dev?format=env"'
      u 'ENVMGR_HOME=$HOME/lab/offline envmgr config logout demo-app/dev; rm -rf $HOME/lab/offline'
      has "$out" demo-app
    }
    t 3.5 t_offline "with the config server down the cached values are used"
    if [ $LAB_TEST_CONFIG_CHANGES = 1 ]; then
      source lab/tests/host/3-config-changes.sh
    else
      skip 3.11-3.14 "config server changes: opt in with --config-changes (not run yet)"
    fi
    source lab/tests/host/6-parent.sh
    source lab/tests/host/7-api.sh
  fi

  if want browser; then
    mkdir -p lab/tests/results/browser
    t_seed() {
      s 'envmgr parent set laptop e2e-web GREETING seeded-value && envmgr parent set laptop e2e-del A 1'
      u 'envmgr profile hosts add e2e-web 127.0.0.1 panel.lab.test'
      s 'envmgr parent hosts laptop add 10.0.0.20 web.lab.test'
      sleep 3 # the inventory with these reaches the hub
    }
    t 7.0 t_seed "seed the data the browser tests read"
    want destructive && export DESTRUCTIVE=1 || export DESTRUCTIVE=0
    compose run --rm -T e2e </dev/null 2>&1
    rc=$?
    [ $rc = 0 ] && echo "ok 7a browser suite" || echo "not ok 7a browser suite (exit $rc)"
    t_after_browser() {
      has "$(u 'envmgr profile show e2e-web --reveal')" set-from-panel
      if [ "$DESTRUCTIVE" = 1 ]; then
        s 'envmgr parent revoke laptop && lab-invite' && u lab-join # 7.9 removed a grant
        within 30 s "envmgr parent agents | grep -q '^laptop.*yes'"
      fi
      s 'envmgr parent hosts laptop remove web.lab.test'
      u 'envmgr profile delete e2e-web; envmgr profile delete e2e-tpl; true'
    }
    t 7.5u t_after_browser "what the panel wrote is on the user machine"
  fi

  if want destructive; then source lab/tests/host/8-destructive.sh; fi
}

main 2>&1 | tee "$log"
[ $keep = 1 ] && echo "# stack left running: $COMPOSE -p envmgr-lab-test (panel port $LAB_PANEL_PORT)" || down
pass=$(grep -c '^ok ' "$log") fail=$(grep -c '^not ok ' "$log") skipped=$(grep -c '^skip ' "$log") known=$(grep -c '^known ' "$log")
echo "# pass=$pass fail=$fail known=$known skip=$skipped log=$log" | tee -a "$log"
[ "$fail" = 0 ]
