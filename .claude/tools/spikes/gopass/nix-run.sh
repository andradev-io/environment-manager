#!/usr/bin/env bash
# Run one spike script (or all) with the tools from nixpkgs; nothing is installed system-wide.
# Usage: bash nix-run.sh [t-output.sh|t-sync.sh|t-gpg-locked.sh|t-age.sh|all]
here=$(cd "$(dirname "$0")" && pwd)
what=${1:-all}
[ "$what" = all ] && what="t-output.sh t-sync.sh t-gpg-locked.sh t-age.sh"
for s in $what; do
  echo "######## $s"
  nix --extra-experimental-features "nix-command flakes" shell \
    nixpkgs#gopass nixpkgs#gnupg nixpkgs#git nixpkgs#util-linux nixpkgs#age \
    nixpkgs#expect nixpkgs#pinentry-curses nixpkgs#procps \
    -c bash "$here/$s"
done
