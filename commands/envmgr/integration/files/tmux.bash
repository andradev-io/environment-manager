# envmgr for tmux, bash part (printed by: envmgr integration print tmux --shell bash)
# Add at the END of ~/.bashrc. See "envmgr integration print tmux" for the rest.
#
# Needs bash 4.4 or later (PS0); older bash shows nothing, since the pane could
# not be cleared while a command runs. Each command line costs one subshell and
# one or two runs of tmux. An empty Enter starts nothing.

@SETHOME@
# __envmgr_tmux_shown is what the pane holds; unset means unknown.
__envmgr_tmux_precmd() {
  local ret=$?
@READ@  local text="${profile:+envmgr:$profile}"
  if [ -n "$server" ]; then
    text="$text${text:+ }cfg:$server"
    if [ "$access" = write ]; then text="$text"'!'; fi
  fi
  if [ -n "$__envmgr_tmux_ran" ]; then unset __envmgr_tmux_shown; __envmgr_tmux_ran=; fi
  if [ "${__envmgr_tmux_shown-?}" != "$text" ]; then
    if [ -n "$text" ]; then
      command tmux set-option -p -t "$TMUX_PANE" @envmgr "$text" 2>/dev/null
    else
      command tmux set-option -p -u -t "$TMUX_PANE" @envmgr 2>/dev/null
    fi
    __envmgr_tmux_shown=$text
  fi
  return $ret
}
# Runs in a subshell, from PS0.
__envmgr_tmux_preexec() {
  if [ -n "${__envmgr_tmux_shown-?}" ]; then
    command tmux set-option -p -u -t "$TMUX_PANE" @envmgr >/dev/null 2>&1
  fi
}
if [ -n "${TMUX-}" ] && [ -n "${TMUX_PANE-}" ] &&
  ((BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4))); then
  __envmgr_tmux_x=' ' __envmgr_tmux_ran=
  # The first part prints nothing and notes, in this shell, that a command ran.
  case "${PS0-}" in
    *__envmgr_tmux_preexec*) ;;
    *) PS0='${__envmgr_tmux_x:$((__envmgr_tmux_ran=1,0)):0}$(__envmgr_tmux_preexec)'"${PS0-}" ;;
  esac
  case "${PROMPT_COMMAND[*]:-}" in
    *__envmgr_tmux_precmd*) ;;
    *)
      if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
        PROMPT_COMMAND+=(__envmgr_tmux_precmd)
      else
        PROMPT_COMMAND="${PROMPT_COMMAND-}"$'\n__envmgr_tmux_precmd'
      fi
      ;;
  esac
fi
