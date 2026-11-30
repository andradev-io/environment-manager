#!/usr/bin/env bash
# Runs install-check jobs in new, throwaway containers (podman or docker).
# Used by the GitHub workflow (docker) and by local-podman.sh (podman).
#
#   ENVMGR_TEST_PACKAGES=1 bash scripts/ci/packages/container.sh run \
#       --bin-dir <dir> --results <dir> [--engine podman|docker] \
#       [--pull never|missing] [--with-go <goroot> <gomodcache> <src>] <job>...
#   bash scripts/ci/packages/container.sh jobs
#
# What a container gets:
#   - the binaries folder (envmgr builds and the catalog copy), read-only, at
#     /opt/envmgr-ci/bin, and this scripts folder, read-only, at
#     /opt/envmgr-ci/scripts. No other host folder: no home, no source, no
#     socket, no secrets. (--with-go adds a Go tree, module cache and the
#     source, all read-only, for the CI-only real-gopass test.)
#   - three variables: ENVMGR_TEST_PACKAGES=1, the job name and a random
#     marker token; it writes the token to /run/envmgr-ci/throwaway first,
#     which is what lets run-job.sh run there (lib.sh, ci_guard).
#   - no --privileged, no added capabilities, the engine's default network.
# --pull never (the default) makes the engine refuse an image that is not
# already present, so a run never downloads an image by itself.
# Each container is kept until its results are copied out, then removed.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=images.sh
. "$here/images.sh"

usage() {
  sed -n '2,10p' "${BASH_SOURCE[0]}" >&2
  exit 2
}

cmd=${1:-}
[ -n "$cmd" ] || usage
shift

case "$cmd" in
  jobs)
    for j in apt-debian apt-ubuntu dnf pacman nix sudo-allowed sudo-password gopass-debian gopass-ubuntu \
      gopass-dnf gopass-pacman gopass-nix sweep-apt sweep-dnf sweep-pacman sweep-nix; do
      img=$(job_image "$j")
      printf '%-15s %s\n                %s\n' "$j" "$(img_label "$img")" "$img"
    done
    exit 0
    ;;
  run) ;;
  *) usage ;;
esac

if [ "${ENVMGR_TEST_PACKAGES:-}" != 1 ]; then
  echo "container.sh: refusing to run: ENVMGR_TEST_PACKAGES is not 1 (these jobs install real packages in containers)" >&2
  exit 2
fi

engine=podman pull=never bin= results= goroot= gomod= src=
jobs=()
while [ $# -gt 0 ]; do
  case "$1" in
    --engine) engine=${2:?}; shift 2 ;;
    --pull) pull=${2:?}; shift 2 ;;
    --bin-dir) bin=${2:?}; shift 2 ;;
    --results) results=${2:?}; shift 2 ;;
    --with-go) goroot=${2:?}; gomod=${3:?}; src=${4:?}; shift 4 ;;
    -*) usage ;;
    *) jobs+=("$1"); shift ;;
  esac
done
case "$engine" in podman | docker) ;; *) echo "container.sh: engine must be podman or docker" >&2; exit 2 ;; esac
case "$pull" in never | missing) ;; *) echo "container.sh: --pull must be never or missing" >&2; exit 2 ;; esac
[ -n "$bin" ] && [ -d "$bin" ] || { echo "container.sh: --bin-dir <dir> with the envmgr builds is required" >&2; exit 2; }
[ -n "$results" ] || { echo "container.sh: --results <dir> is required" >&2; exit 2; }
[ ${#jobs[@]} -gt 0 ] || { echo "container.sh: name at least one job" >&2; exit 2; }
for j in "${jobs[@]}"; do
  job_image "$j" >/dev/null || { echo "container.sh: $j is not a container job" >&2; exit 2; }
done
for b in envmgr envmgr-probe; do
  [ -f "$bin/$b" ] || { echo "container.sh: $bin/$b is missing (run build-binaries.sh)" >&2; exit 2; }
done
mkdir -p "$results"
results=$(cd "$results" && pwd)

# Stage the binaries in a private folder with the execute bit set (a Windows
# drive seen from WSL may not keep it); that copy is what gets mounted.
stage=$(mktemp -d)
cp -R "$bin/." "$stage/"
chmod 0755 "$stage"/envmgr*
chmod -R a+rX "$stage"
bin=$stage

current=
cleanup() {
  if [ -n "$current" ]; then
    "$engine" rm -f "$current" >/dev/null 2>&1 || true
  fi
  rm -rf "$stage"
}
trap cleanup EXIT
trap 'echo "container.sh: interrupted" >&2; exit 130' INT TERM

token() { od -An -tx1 -N16 /dev/urandom | tr -d ' \n'; }

summary=()
failed=0
for job in "${jobs[@]}"; do
  img=$(job_image "$job")
  name=envmgr-ci-$job-$(token | cut -c1-8)
  marker=$(token)
  mounts=(-v "$bin:/opt/envmgr-ci/bin:ro" -v "$here:/opt/envmgr-ci/scripts:ro")
  extra_env=()
  if [ -n "$goroot" ]; then
    mounts+=(-v "$goroot:/opt/envmgr-ci/go:ro" -v "$gomod:/opt/envmgr-ci/gomod:ro" -v "$src:/opt/envmgr-ci/src:ro")
    extra_env=(-e ENVMGR_CI_SRC=/opt/envmgr-ci/src)
  fi
  echo "==== $job in $(img_label "$img")"
  echo "     $img"
  current=$name
  set +e
  "$engine" run --name "$name" --pull="$pull" --hostname envmgr-ci --pids-limit 4096 \
    "${mounts[@]}" \
    -e ENVMGR_TEST_PACKAGES=1 -e "ENVMGR_CI_MARKER=$marker" -e "ENVMGR_CI_JOB=$job" \
    ${extra_env[@]+"${extra_env[@]}"} \
    "$img" bash -c 'mkdir -p /run/envmgr-ci && printf %s "$ENVMGR_CI_MARKER" >/run/envmgr-ci/throwaway && exec bash /opt/envmgr-ci/scripts/run-job.sh "$ENVMGR_CI_JOB"'
  code=$?
  set -e
  mkdir -p "$results/$job"
  # podman can still be cleaning up the exited container, and then the first
  # copy says /results does not exist: try a few times before giving up.
  copy_error=
  for attempt in 1 2 3 4 5; do
    if copy_error=$("$engine" cp "$name:/results/." "$results/$job/" 2>&1); then
      copy_error=
      break
    fi
    [ "$attempt" = 5 ] || sleep 1
  done
  [ -z "$copy_error" ] || echo "container.sh: no results could be copied from $job: $copy_error" >&2
  "$engine" rm -f "$name" >/dev/null 2>&1 || true
  current=
  echo "$code" >"$results/$job/container-exit"
  # Exit 0 without a recorded assertion proves nothing: that is a failure.
  if [ "$code" != 0 ]; then
    summary+=("FAIL  $job (exit $code)"); failed=1
  elif [ ! -s "$results/$job/assertions.txt" ]; then
    summary+=("FAIL  $job (exit 0, but no assertions were copied out)"); failed=1
  else
    summary+=("PASS  $job")
  fi
done

echo
echo "==== summary (per-assertion results in $results/<job>/assertions.txt)"
for line in "${summary[@]}"; do echo "$line"; done
for job in "${jobs[@]}"; do
  f=$results/$job/assertions.txt
  [ -f "$f" ] || { echo "  $job: no assertions recorded"; continue; }
  while IFS= read -r l; do
    case "$l" in FAIL* | GAP*) echo "  $job: $l" ;; esac
  done <"$f"
done
exit "$failed"
