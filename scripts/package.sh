#!/usr/bin/env bash
# Build and package one release target.
#
#   scripts/package.sh <version> <os> <arch> <outdir>
#
# version  without the leading "v" (1.2.3 or 1.2.3-rc.1)
# os       linux | darwin | windows
# arch     amd64 | arm64
#
# Writes <outdir>/envmgr_<version>_<os>_<arch>.tar.gz (linux, darwin) or .zip
# (windows). The archive holds envmgr (envmgr.exe), LICENSE and README.md at its
# top level. Asset names are a contract with `envmgr update`: see
# .claude/docs/releases.md.
#
# The binary embeds the admin panel UI from internal/web/dist (go:embed). In
# git that folder holds only a placeholder page; `make panel` builds the UI
# into it. Without that build the script still packages, with a note on
# stderr. ENVMGR_REQUIRE_PANEL=1 (the release workflow sets it) refuses
# instead: before the build internal/web/dist must hold a panel build, and
# after it the binary must carry that build, so a release never ships the
# placeholder.
set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "usage: $0 <version> <os> <arch> <outdir>" >&2
  exit 2
fi
version="$1" goos="$2" goarch="$3" outdir="$4"

case "$version" in v*) echo "version must not start with v: $version" >&2; exit 2 ;; esac
case "$goos" in linux | darwin | windows) ;; *) echo "unsupported os: $goos" >&2; exit 2 ;; esac
case "$goarch" in amd64 | arm64) ;; *) echo "unsupported arch: $goarch" >&2; exit 2 ;; esac
require_panel="${ENVMGR_REQUIRE_PANEL:-0}"
case "$require_panel" in 0 | 1) ;; *) echo "ENVMGR_REQUIRE_PANEL must be 1 or 0: $require_panel" >&2; exit 2 ;; esac

root="$(cd "$(dirname "$0")/.." && pwd)"
panel="$root/internal/web/dist"

# panel_assets prints the files the panel's index.html loads from assets/
# (/assets/<name>), one per line. The placeholder page loads none.
panel_assets() {
  grep -o -E '/assets/[A-Za-z0-9._-]+' "$panel/index.html" | sort -u || true
}

# panel_problem prints why internal/web/dist is not a panel build, and nothing
# when it is one: an index.html that is not the placeholder page and loads at
# least one file from assets/, every one of them there.
panel_problem() {
  local index="$panel/index.html" assets asset
  if [ ! -f "$index" ]; then
    echo "internal/web/dist/index.html is missing"
    return
  fi
  if grep -q -F "Admin panel UI not built" "$index"; then
    echo "internal/web/dist/index.html is the placeholder page"
    return
  fi
  assets="$(panel_assets)"
  if [ -z "$assets" ]; then
    echo "internal/web/dist/index.html loads nothing from assets/"
    return
  fi
  while IFS= read -r asset; do
    if [ ! -f "$panel$asset" ] || [ ! -s "$panel$asset" ]; then
      echo "internal/web/dist/index.html loads $asset, which is missing or empty"
      return
    fi
  done <<<"$assets"
}

problem="$(panel_problem)"
if [ -n "$problem" ]; then
  if [ "$require_panel" = 1 ]; then
    echo "ENVMGR_REQUIRE_PANEL=1: no admin panel build to embed: $problem; run make panel first" >&2
    exit 1
  fi
  echo "note: this build serves no admin panel UI ($problem); make panel builds it" >&2
fi

mkdir -p "$outdir"
outdir="$(cd "$outdir" && pwd)"

name="envmgr_${version}_${goos}_${goarch}"
bin="envmgr"
[ "$goos" = "windows" ] && bin="envmgr.exe"

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/$name"

pkg="github.com/andradev-io/environment-manager/internal/buildinfo"
commit="$(git -c safe.directory='*' -C "$root" rev-parse HEAD 2>/dev/null || echo unknown)"
date="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
ldflags="-s -w -X ${pkg}.Version=${version} -X ${pkg}.Commit=${commit} -X ${pkg}.Date=${date}"

echo "building $name"
(cd "$root" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$stage/$name/$bin" .)

# The binary itself must carry the panel build: the name of every file its
# index.html loads is in the build's index.html and file list, and nowhere
# else.
if [ "$require_panel" = 1 ]; then
  while IFS= read -r asset; do
    if ! grep -q -a -F "${asset#/}" "$stage/$name/$bin"; then
      echo "ENVMGR_REQUIRE_PANEL=1: the built $bin does not embed ${asset#/} from internal/web/dist" >&2
      exit 1
    fi
  done <<<"$(panel_assets)"
fi
cp "$root/LICENSE" "$root/README.md" "$stage/$name/"
chmod 0755 "$stage/$name/$bin"

# The archive's files sit at its top level, not inside a folder.
cd "$stage/$name"
if [ "$goos" = "windows" ]; then
  out="$outdir/$name.zip"
  rm -f "$out"
  if command -v zip >/dev/null 2>&1; then
    zip -q -X "$out" "$bin" LICENSE README.md
  elif command -v bsdtar >/dev/null 2>&1; then
    bsdtar -a -cf "$out" "$bin" LICENSE README.md
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$out" "$bin" LICENSE README.md <<'PY'
import sys, zipfile
out, *files = sys.argv[1:]
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
    for f in files:
        z.write(f)
PY
  else
    echo "no zip tool found: install zip, bsdtar or python3" >&2
    exit 1
  fi
else
  out="$outdir/$name.tar.gz"
  tar -czf "$out" "$bin" LICENSE README.md
fi
echo "wrote $out"
