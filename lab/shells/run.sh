#!/usr/bin/env bash
# Builds localhost/envmgr-shelllab with podman and runs one throwaway container
# without network. Linux or WSL.
#
#   lab/shells/run.sh                  run all tests, results in lab/shells/results/
#   lab/shells/run.sh --attach         one tmux window per shell, to try by hand
#   options: --no-build (use the image as it is), --no-cache (rebuild all),
#            --timeout SECONDS (whole test run, default 300)
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd "$here/../.." && pwd)
image=localhost/envmgr-shelllab

attach=0 build=1 timeout=300
build_args=()
while [ $# -gt 0 ]; do
  case $1 in
    --attach) attach=1 ;;
    --no-build) build=0 ;;
    --no-cache) build_args+=(--no-cache) ;;
    --timeout) timeout=${2:?--timeout needs a number}; shift ;;
    *) sed -n '2,8p' "${BASH_SOURCE[0]}" >&2; exit 2 ;;
  esac
  shift
done

command -v podman >/dev/null || { echo "run.sh: podman not found (on Windows run this inside WSL)" >&2; exit 2; }
if [ "$build" = 1 ]; then
  podman build ${build_args[@]+"${build_args[@]}"} -t "$image" -f "$here/Dockerfile" "$repo"
fi

name=envmgr-shelllab-$$-$RANDOM
# Only ever this run's own container.
trap 'podman rm -f "$name" >/dev/null 2>&1 || true' EXIT
trap 'exit 130' INT TERM
run=(podman run --rm --name "$name" --hostname shelllab --network none --pull=never)

if [ "$attach" = 1 ]; then
  echo "tmux: Ctrl-b n/p next/previous window, Ctrl-b w list, Ctrl-b d leave (removes the container)"
  "${run[@]}" -it -e "TERM=${TERM:-xterm-256color}" "$image" /opt/lab/attach.sh
  exit
fi

results=$here/results
mkdir -p "$results"
# Files of an earlier run.
rm -f -- "$results"/*.tsv "$results"/*.log "$results"/*.exit "$results"/*.time "$results"/*.txt

# The summary goes to stderr while the container runs; /results comes back as a
# tar on stdout, so no host folder is mounted.
status=0
"${run[@]}" -e "LAB_TIMEOUT=$timeout" "$image" bash -c '
  { /opt/lab/versions.sh >/results/versions.txt; v=$?; cat /results/versions.txt
    /opt/lab/parallel.sh; p=$?; } >&2
  cd /results && tar -cf - -- *
  [ "$v" = 0 ] && [ "$p" = 0 ]' |
  tar -xf - -C "$results" --no-same-owner --no-same-permissions -m || status=$?
echo "run.sh: results in $results"
[ "$status" = 0 ] || echo "run.sh: FAILED (exit $status)" >&2
exit "$status"
