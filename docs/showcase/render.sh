#!/usr/bin/env bash
# Render the showcase GIFs/PNGs from the .tape files (Linux or WSL).
#
#   docs/showcase/render.sh            # all tapes
#   docs/showcase/render.sh tui        # one tape (name without .tape)
#
# Needs Go and VHS (https://github.com/charmbracelet/vhs) with ttyd + ffmpeg.
# With Nix, VHS is fetched for you. Everything runs in a sandbox under
# /tmp/envmgr-demo; your profiles, hosts file and dotfiles are not touched.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"
export SHOWCASE="$root/docs/showcase"
export ENVMGR_BIN="$(mktemp -d)"
trap 'rm -rf "$ENVMGR_BIN"' EXIT

GOFLAGS=-buildvcs=false go build -o "$ENVMGR_BIN/envmgr" .

if command -v vhs >/dev/null 2>&1; then
  run=(vhs)
elif command -v nix >/dev/null 2>&1; then
  nixc=(nix --extra-experimental-features "nix-command flakes")
  run=("${nixc[@]}" shell nixpkgs#vhs -c vhs)
  # The nix Chromium finds no fonts on its own and renders blank frames.
  if [ -z "${FONTCONFIG_FILE:-}" ]; then
    FONTCONFIG_FILE="$("${nixc[@]}" build --impure --no-link --print-out-paths --expr \
      'let p = (builtins.getFlake "nixpkgs").legacyPackages.${builtins.currentSystem}; in p.makeFontsConf { fontDirectories = [ p.dejavu_fonts p.jetbrains-mono ]; }')"
    export FONTCONFIG_FILE
  fi
else
  echo "render.sh: install vhs (+ ttyd, ffmpeg) or nix" >&2
  exit 1
fi

# Chromium refuses to start as root (WSL default user) without this.
[ "$(id -u)" = 0 ] && export VHS_NO_SANDBOX=true

mkdir -p docs/showcase/media
tapes=("$SHOWCASE"/*.tape)
if [ "$#" -gt 0 ]; then tapes=(); for n in "$@"; do tapes+=("$SHOWCASE/$n.tape"); done; fi
for t in "${tapes[@]}"; do
  echo "== $(basename "$t")"
  "${run[@]}" "$t"
done
