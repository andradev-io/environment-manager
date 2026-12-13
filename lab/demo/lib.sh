# Shared by the demo recording scripts: the demo stack has its own compose project and ports, so a lab used by hand
# is not touched. Sourced from the repository root.
export LAB_PANEL_PORT=7782 LAB_CONFIG_PORT=8092 LAB_AUTO_JOIN=0
export LAB_DOTFILES= LAB_DOTFILES_DIR= LAB_GOPASS_EMAIL= LAB_GOPASS_NAME= LAB_GOPASS_STORE= \
  LAB_GOPASS_CRYPTO= LAB_GOPASS_PASSPHRASE= LAB_GOPASS_KEY_FILE=
PROJECT=envmgr-lab-demo
if [ -z "${COMPOSE:-}" ]; then
  if docker compose version >/dev/null 2>&1; then COMPOSE="docker compose"; else COMPOSE=podman-compose; fi
fi
compose() { $COMPOSE -p $PROJECT --profile e2e "$@"; }
