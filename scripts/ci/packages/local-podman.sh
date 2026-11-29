#!/usr/bin/env bash
# Local runner for the Linux install checks under podman in WSL (phase 5
# plan, section 0: real installs are verified in local containers).
#
#   bash scripts/ci/packages/local-podman.sh images      # pinned images, which are present
#   bash scripts/ci/packages/local-podman.sh downloads   # what pull and run would download
#   bash scripts/ci/packages/local-podman.sh pull        # shows the images, asks, then pulls
#   ENVMGR_TEST_PACKAGES=1 bash scripts/ci/packages/local-podman.sh run \
#       --bin-dir <dir> [--results <dir>] [job...]
#
# Default jobs: apt-debian apt-ubuntu dnf pacman nix sudo-allowed
# sudo-password gopass-debian. The real-gopass jobs need Go in the container
# and run in GitHub CI only.
#
# Build the binaries on the host first (Windows, Git Bash or PowerShell with
# bash), for linux/amd64 with CGO off:
#   bash scripts/ci/packages/build-binaries.sh <dir>
# then pass the WSL path of <dir> (e.g. /mnt/c/...) with --bin-dir.
#
# `run` uses --pull=never: an image that was not pulled with `pull` is an
# error, so a run never downloads an image. Packages are downloaded inside
# the containers by the package managers (see `downloads`). Nothing runs on
# this machine itself except podman: no package manager, no sudo.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=images.sh
. "$here/images.sh"

ALL_IMAGES="$IMG_DEBIAN $IMG_UBUNTU $IMG_FEDORA $IMG_ARCH $IMG_NIX"

need_podman() {
  command -v podman >/dev/null 2>&1 || { echo "local-podman: podman is not installed here" >&2; exit 2; }
}

present() { podman image exists "$1" 2>/dev/null; }

show_images() {
  local img
  for img in $ALL_IMAGES; do
    printf '  %-48s %s\n' "$(img_label "$img")" "$img"
  done
}

show_downloads() {
  cat <<'EOF'
Images (linux/amd64, compressed layers + config, measured from the registry
manifests on 2026-11-29; pulled once each):
  docker.io/library/debian      trixie (trixie-20261123)          49.4 MB
  docker.io/library/ubuntu      26.04 (resolute-20261105.1)       42.2 MB
  docker.io/library/fedora      45                                71.9 MB
  docker.io/library/archlinux   base-20261122.0.629543           134.5 MB
  docker.io/nixos/nix           2.36.0                           170.9 MB
                                                       images  ~469   MB

Inside the containers, per run (m = measured from index/package pages,
e = estimate):
  apt-debian     apt-get update ~10 (m) + wget jq ripgrep fd-find bat unzip and deps ~13 (e)   ~23 MB
  apt-ubuntu     apt-get update ~22 (m) + the same set ~13.5 (e)                              ~35 MB
  sudo-allowed   apt-get update ~22 (m) + sudo, jq ripgrep fd-find bat wget ~9 (e)            ~31 MB
  sudo-password  apt-get update ~22 (m) + sudo ~1.2 (e)                                       ~23 MB
  dnf            dnf makecache 20-42 (m) + wget2-wget jq ripgrep fd-find bat unzip ~9 (e)  ~30-51 MB
  pacman         pacman -Syu: dbs 9.2 (m) + upgrade 0-100 (e, ~30) + the set 7.9 (m)         ~47 MB
  nix            flake registry + nixpkgs tarball ~48 (e) + closures 8-24 (m/e)           ~55-75 MB
  gopass-debian  nothing (no package manager runs)                                           0 MB
                                                         jobs  ~245-285 MB
Total for one run of all 8 jobs: about 0.75 GB (range 0.65-0.85 GB).
EOF
}

cmd=${1:-}
[ $# -gt 0 ] && shift
case "$cmd" in
  images)
    need_podman
    echo "Pinned images (by linux/amd64 manifest digest):"
    local_img=
    for local_img in $ALL_IMAGES; do
      if present "$local_img"; then s=present; else s="not pulled"; fi
      printf '  %-11s %-48s %s\n' "$s" "$(img_label "$local_img")" "$local_img"
    done
    ;;
  downloads) show_downloads ;;
  pull)
    need_podman
    echo "local-podman pull would download these images from docker.io (Docker Hub):"
    show_images
    echo
    show_downloads
    echo
    if [ ! -t 0 ] || [ ! -r /dev/tty ]; then
      echo "local-podman: pull asks on a terminal; nothing was downloaded" >&2
      exit 2
    fi
    printf 'Download the images that are not present yet? [y/N] ' >/dev/tty
    answer=
    IFS= read -r answer </dev/tty || answer=
    case "$answer" in
      y | Y | yes | YES) ;;
      *) echo "Nothing was downloaded."; exit 0 ;;
    esac
    for img in $ALL_IMAGES; do
      if present "$img"; then
        echo "present: $img"
      else
        podman pull "$img"
      fi
    done
    ;;
  run)
    need_podman
    if [ "${ENVMGR_TEST_PACKAGES:-}" != 1 ]; then
      echo "local-podman: refusing to run: ENVMGR_TEST_PACKAGES is not 1 (the jobs install real packages in containers)" >&2
      exit 2
    fi
    bin=${ENVMGR_CI_BIN_DIR:-} results=
    jobs=()
    while [ $# -gt 0 ]; do
      case "$1" in
        --bin-dir) bin=${2:?}; shift 2 ;;
        --results) results=${2:?}; shift 2 ;;
        -*) echo "local-podman: unknown flag $1" >&2; exit 2 ;;
        *) jobs+=("$1"); shift ;;
      esac
    done
    [ -n "$bin" ] || { echo "local-podman: --bin-dir <dir> is required (build-binaries.sh output)" >&2; exit 2; }
    [ ${#jobs[@]} -gt 0 ] || read -r -a jobs <<<"$LOCAL_JOBS"
    results=${results:-$PWD/envmgr-ci-results-$(date +%Y%m%d-%H%M%S)}
    missing=0
    for j in "${jobs[@]}"; do
      img=$(job_image "$j") || { echo "local-podman: $j is not a container job" >&2; exit 2; }
      if ! present "$img"; then
        echo "local-podman: $j needs $(img_label "$img"), which is not pulled: $img" >&2
        missing=1
      fi
    done
    if [ "$missing" = 1 ]; then
      echo "local-podman: run 'local-podman.sh pull' first; nothing was started" >&2
      exit 2
    fi
    exec bash "$here/container.sh" run --engine podman --pull never --bin-dir "$bin" --results "$results" "${jobs[@]}"
    ;;
  *)
    sed -n '2,22p' "${BASH_SOURCE[0]}" >&2
    exit 2
    ;;
esac
