#!/bin/bash
# Ground truth for nixpkgs: the channel's packages.json (served brotli-encoded,
# so curl --compressed decodes it). Writes "<attr>\t<pname>\t<homepages>" to
# $1/nix_index.tsv. Run under Linux (WSL): bash fetch_nix.sh <cache-dir>
set -euo pipefail
out="${1:?cache dir}"
mkdir -p "$out"
ua="envmgr-mapping-spike (+https://github.com/andradev-io/environment-manager)"
raw="$out/nixos-unstable-packages.json"
if [ ! -s "$raw" ]; then
  curl -sSfL --compressed -A "$ua" -o "$raw" https://channels.nixos.org/nixos-unstable/packages.json.br
fi
jq -r '.packages | to_entries[] | [.key, (.value.pname // ""),
  ((.value.meta.homepage // "") | if type == "array" then join(" ") else . end)] | @tsv' \
  "$raw" > "$out/nix_index.tsv"
wc -l "$out/nix_index.tsv"
