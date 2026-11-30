#!/usr/bin/env bash
# Builds the envmgr binaries the install checks run, into <out>:
#   envmgr            the normal build (what a release is)
#   envmgr-probe      -tags envmgr_preflightprobe: every preflight counts as
#                     proven (a test build, never published; it proved the
#                     apt, dnf and pacman preflights, which the normal build
#                     now treats as proven too, so it differs only by its
#                     warning)
#   envmgr-catalogci  -tags envmgr_catalogci,envmgr_preflightprobe: also
#                     allows --yes --catalog under CI=true (catalog sweep)
# and a copy of the built-in catalog in <out>/catalog.
#
#   bash scripts/ci/packages/build-binaries.sh <out> [goos goarch]
#
# Default goos/goarch: linux amd64 (the containers), CGO off. It only runs
# `go build`; it installs nothing. Run it from the module root or anywhere:
# it finds the module from its own location. It needs no network when the
# module cache is filled (GOPROXY=off works).
set -euo pipefail

out=${1:?usage: build-binaries.sh <out> [goos goarch]}
goos=${2:-linux}
goarch=${3:-amd64}
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../../.." && pwd)
[ -f "$root/go.mod" ] || { echo "build-binaries: no go.mod at $root" >&2; exit 1; }

ext=
[ "$goos" = windows ] && ext=.exe
mkdir -p "$out/catalog/packages"

build() {
  local name=$1 tags=$2
  echo "build-binaries: $name ($goos/$goarch${tags:+, tags $tags})"
  (cd "$root" && CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
    go build -buildvcs=false ${tags:+-tags "$tags"} -o "$out/$name$ext" .)
}

build envmgr ""
build envmgr-probe envmgr_preflightprobe
build envmgr-catalogci envmgr_catalogci,envmgr_preflightprobe

cp "$root/internal/packages/catalog/builtin/index.json" "$out/catalog/index.json"
cp "$root"/internal/packages/catalog/builtin/packages/*.yaml "$out/catalog/packages/"
echo "build-binaries: done in $out"
