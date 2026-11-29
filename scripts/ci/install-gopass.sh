#!/usr/bin/env bash
# Installs a pinned gopass release into <dir> for CI, after checking its
# SHA-256 against the value pinned below. It does not run gopass.
#
#   bash scripts/ci/install-gopass.sh "$RUNNER_TEMP/gopass-bin"
#
# Versions are the ones the gopass spike ran (1.17.3 on Windows, 1.17.4 on
# Linux; macOS was never run, so it gets 1.17.4). The checksums come from each
# release's gopass_<version>_SHA256SUMS file and matched the asset digests
# GitHub reports for the release (checked 2026-11-28). To change a version,
# take the new values from that file; never compute them from a download.
# Not the Debian/Ubuntu "gopass" package: that is an unrelated tool.
set -euo pipefail

dest=${1:?usage: install-gopass.sh <dir>}

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64)
    version=1.17.4 asset=gopass-1.17.4-linux-amd64.tar.gz
    sha256=fe63584ba2275409c54d060d7f601de24d03ca980b11e617cd30cd9c4814597a ;;
  Darwin-arm64)
    version=1.17.4 asset=gopass-1.17.4-darwin-arm64.tar.gz
    sha256=b052f36631e619fa9391edeee581d1f3937c4c41d432aa4ba673b53401800c0f ;;
  Darwin-x86_64)
    version=1.17.4 asset=gopass-1.17.4-darwin-amd64.tar.gz
    sha256=c02174953a396c4c457f238505f2efa1cb5eee9439087654d7d3d7e72e978495 ;;
  MINGW*-x86_64 | MSYS*-x86_64 | CYGWIN*-x86_64)
    version=1.17.3 asset=gopass-1.17.3-windows-amd64.zip
    sha256=16b3300f711c7b3936687dadedf9673b5dc98bd85cc0f569b5f37e1ffcc733ac ;;
  *)
    echo "install-gopass: no pinned gopass for $(uname -s) $(uname -m)" >&2
    exit 1 ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

curl -fsSL --retry 3 -o "$work/$asset" \
  "https://github.com/gopasspw/gopass/releases/download/v$version/$asset"

if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$work/$asset" | cut -d' ' -f1)
else
  actual=$(shasum -a 256 "$work/$asset" | cut -d' ' -f1)
fi
if [ "$actual" != "$sha256" ]; then
  echo "install-gopass: $asset has SHA-256 $actual, expected $sha256" >&2
  exit 1
fi
echo "install-gopass: $asset verified (sha256 $sha256)"

mkdir -p "$work/x" "$dest"
case "$asset" in
  *.zip)
    if command -v unzip >/dev/null 2>&1; then
      unzip -q "$work/$asset" -d "$work/x"
    else
      "$SYSTEMROOT/System32/tar.exe" -xf "$(cygpath -w "$work/$asset")" -C "$(cygpath -w "$work/x")"
    fi
    exe=gopass.exe ;;
  *)
    tar -xzf "$work/$asset" -C "$work/x"
    exe=gopass ;;
esac

found=$(find "$work/x" -type f -name "$exe" | head -n 1)
if [ -z "$found" ]; then
  echo "install-gopass: no $exe in $asset" >&2
  exit 1
fi
cp "$found" "$dest/$exe"
chmod +x "$dest/$exe"
echo "install-gopass: gopass $version installed as $dest/$exe"
