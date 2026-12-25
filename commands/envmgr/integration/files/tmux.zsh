# envmgr for tmux, zsh part (printed by: envmgr integration print tmux --shell zsh)
# Add at the END of ~/.zshrc. See "envmgr integration print tmux" for the rest.
#
# It runs tmux, once, only around a command: to clear the pane's value before the
# command and to set it again after. An empty Enter starts nothing.

@SETHOME@
__envmgr_tmux_text() {
  emulate -L zsh
@READ@  local text="${profile:+envmgr:$profile}"
  if [[ -n "$server" ]]; then
    text+="${text:+ }cfg:$server"
    if [[ "$access" == write ]]; then text+='!'; fi
  fi
  REPLY=$text
}
# __envmgr_tmux_shown is what the pane holds; unset means unknown.
__envmgr_tmux_precmd() {
  local ret=$? REPLY
  if [[ -z "${__envmgr_tmux_first-}" ]]; then
    # First prompt: go after the envmgr hook, even if it was added later.
    typeset -g __envmgr_tmux_first=1
    add-zsh-hook -d precmd __envmgr_tmux_precmd
    add-zsh-hook precmd __envmgr_tmux_precmd
    if (( $+functions[__envmgr_hook] )); then __envmgr_hook; fi
  fi
  __envmgr_tmux_text
  if [[ "${__envmgr_tmux_shown-?}" != "$REPLY" ]]; then
    if [[ -n "$REPLY" ]]; then
      command tmux set-option -p -t "$TMUX_PANE" @envmgr "$REPLY" 2>/dev/null
    else
      command tmux set-option -p -u -t "$TMUX_PANE" @envmgr 2>/dev/null
    fi
    typeset -g __envmgr_tmux_shown=$REPLY
  fi
  return $ret
}
__envmgr_tmux_preexec() {
  if [[ -n "${__envmgr_tmux_shown-?}" ]]; then
    command tmux set-option -p -u -t "$TMUX_PANE" @envmgr 2>/dev/null
  fi
  unset __envmgr_tmux_shown
}
if [[ -n "${TMUX-}" && -n "${TMUX_PANE-}" ]]; then
  autoload -Uz add-zsh-hook
  add-zsh-hook precmd __envmgr_tmux_precmd
  add-zsh-hook preexec __envmgr_tmux_preexec
fi
