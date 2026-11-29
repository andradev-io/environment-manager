# shellcheck shell=bash
# The container images of the install checks, pinned by the digest of their
# linux/amd64 image manifest (not the multi-arch index), so that a pull and a
# run name exactly the same image. Read from the registry's manifest API on
# 2026-11-29; sizes are the compressed layers plus config of that manifest.
# To move an image, take the new amd64 manifest digest from the registry
# (never from a pull) and update the table in local-podman.sh downloads.
#
#   tag                                   index digest (for reference)
#   debian:trixie (trixie-20261123)       sha256:3cda3ca472ce45507a5109c6a3907093e24d9ae67d55954c9a07a45665dafba2
#   ubuntu:26.04 (resolute-20261105.1)    sha256:d66b366dac61b575bee2aef07e9c26e8070096fbe84a3d4d3eb0da069b5d76db
#   fedora:45                             sha256:a7d72ba2745b100a3351087472e5ee7b2450af7cf331e7673007e3817612839c
#   archlinux:base-20261122.0.629543      sha256:375a401bb3c6376b37f40b6dfa25067db37ec78d0b7af67ae6315f43a0184a9d
#   nixos/nix:2.36.0                      sha256:746280551ddc1c72177d1a597c05eacac86dfaa18d5d649bf86411278bcd5470

IMG_DEBIAN=docker.io/library/debian@sha256:1c2fd3096624441883bc13fd646c376664b3ee8a990fde0f6246e567349512e9
IMG_UBUNTU=docker.io/library/ubuntu@sha256:0d5255be560e2d2ddcfbfda88549e9e815ef29e7cd7fc62183d5709e6e2963c6
IMG_FEDORA=docker.io/library/fedora@sha256:53d138f25f6738257c78553d51369b662efc0e0eb1cd1556a2fe0ad5a115be88
IMG_ARCH=docker.io/library/archlinux@sha256:bddb91b7a73f31ed6be307fc8ec75e5dd59ff8ccf6c5a1bbb8205f14702c6b4a
IMG_NIX=docker.io/nixos/nix@sha256:9b6a776642088021e9251e7cdb47988747008178ca2f7398cb3e1b365bde3372

# img_label IMAGE prints its tag for messages.
img_label() {
  case "$1" in
    "$IMG_DEBIAN") echo "debian:trixie (trixie-20261123), 49.4 MB" ;;
    "$IMG_UBUNTU") echo "ubuntu:26.04 (resolute-20261105.1), 42.2 MB" ;;
    "$IMG_FEDORA") echo "fedora:45, 71.9 MB" ;;
    "$IMG_ARCH") echo "archlinux:base-20261122.0.629543, 134.5 MB" ;;
    "$IMG_NIX") echo "nixos/nix:2.36.0, 170.9 MB" ;;
    *) echo "?" ;;
  esac
}

# job_image JOB prints the image a container job runs in (fails for a job
# that runs on a runner, not in a container).
job_image() {
  case "$1" in
    apt-debian | gopass-debian | sweep-apt) echo "$IMG_DEBIAN" ;;
    apt-ubuntu | sudo-allowed | sudo-password | gopass-ubuntu) echo "$IMG_UBUNTU" ;;
    dnf | gopass-dnf | sweep-dnf) echo "$IMG_FEDORA" ;;
    pacman | gopass-pacman | sweep-pacman) echo "$IMG_ARCH" ;;
    nix | gopass-nix | sweep-nix) echo "$IMG_NIX" ;;
    *) return 1 ;;
  esac
}

# The jobs the local podman runner runs by default (the owner chose local
# containers for these; downloading the images still needs their approval).
LOCAL_JOBS="apt-debian apt-ubuntu dnf pacman nix sudo-allowed sudo-password gopass-debian"
