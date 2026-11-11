# Sourced (hidden) at the start of every tape. Builds a throwaway sandbox so
# the demos never touch the real profiles, hosts file or dotfiles.
# Expects $ENVMGR_BIN (dir with the envmgr binary) and $SHOWCASE (this dir).
export DEMO=/tmp/envmgr-demo
rm -rf "$DEMO"; mkdir -p "$DEMO/home"
export HOME="$DEMO/home" ENVMGR_HOME="$DEMO/home/.config/envmgr"
export PATH="$ENVMGR_BIN:$PATH"
export PS1='\[\e[1;32m\]$\[\e[0m\] '
unset ENVMGR_PROFILE ENVMGR_VARS ENVMGR_PINNED
cd "$HOME"
