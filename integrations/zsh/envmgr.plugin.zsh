# envmgr zsh plugin, for oh-my-zsh, antidote and zinit.
# oh-my-zsh: envmgr integration print oh-my-zsh >
#              $ZSH_CUSTOM/plugins/envmgr/envmgr.plugin.zsh, then plugins=(... envmgr)
# antidote:  andradev-io/environment-manager path:integrations/zsh
# zinit:     zinit ice pick"integrations/zsh/envmgr.plugin.zsh"
#            zinit light andradev-io/environment-manager
#
# Always: the function envmgr_prompt_info for themes (it starts no program), e.g.
#   PROMPT='$(envmgr_prompt_info) '$PROMPT
# and completion of envmgr.
#
# Off unless set in ~/.zshrc BEFORE the plugin is loaded:
#   zstyle ':omz:plugins:envmgr' rprompt yes   # show it on the right
#   zstyle ':omz:plugins:envmgr' hook yes      # follow the selected profile
#   zstyle ':omz:plugins:envmgr' aliases yes   # em, emu (use), emd (deactivate)

case "$OSTYPE" in
  darwin*) __envmgr_prompt_home="$HOME/Library/Application Support/envmgr" ;;
  msys*|cygwin*) __envmgr_prompt_home="${APPDATA-}/envmgr" ;;
  *) __envmgr_prompt_home="${XDG_CONFIG_HOME:-$HOME/.config}/envmgr" ;;
esac
envmgr_prompt_info() {
  local ret=$? bang=''
  [[ -o promptbang ]] && bang=1
  emulate -L zsh
  local file profile="${ENVMGR_PROFILE:-}" server="${ENVMGR_CONFIG_SERVER:-}" access="" rest=""
  if [ -z "$server" ] && [ -n "${ENVMGR_CONFIG_URL:-}" ]; then
    server=env-url
  elif [ -z "$server" ]; then
    file="${ENVMGR_HOME:-$__envmgr_prompt_home}/config-server.current"
    if [ -f "$file" ]; then
      { IFS=$' \t\r\n' read -r server access rest < "$file"; } 2>/dev/null || true
    fi
  fi
  profile="${profile//[!ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]/}"
  server="${server//[!ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]/}"
  local text="${profile:+envmgr:$profile}"
  if [[ -n "$server" ]]; then
    text+="${text:+ }"
    if [[ "$access" == write ]]; then
      text+="%F{red}cfg:$server!%f"
    else
      text+="cfg:$server"
    fi
  fi
  # A "!" is doubled where the shell gives it a meaning (PROMPT_BANG).
  if [[ -n "$bang" ]]; then text="${text//'!'/!!}"; fi
  print -rn -- "$text"
  return $ret
}
if zstyle -t ':omz:plugins:envmgr' rprompt; then
# envmgr prompt (zsh): show the active profile and the current config server.
case "$OSTYPE" in
  darwin*) __envmgr_prompt_home="$HOME/Library/Application Support/envmgr" ;;
  msys*|cygwin*) __envmgr_prompt_home="${APPDATA-}/envmgr" ;;
  *) __envmgr_prompt_home="${XDG_CONFIG_HOME:-$HOME/.config}/envmgr" ;;
esac
__envmgr_prompt() {
  local ret=$? bang=''
  [[ -o promptbang ]] && bang=1
  emulate -L zsh
  if [[ -z "${__envmgr_prompt_last-}" ]]; then
    # First prompt: go after everything the rest of .zshrc added, and let the
    # envmgr hook set the profile first if it was added later than this.
    typeset -g __envmgr_prompt_last=1
    add-zsh-hook -d precmd __envmgr_prompt
    add-zsh-hook precmd __envmgr_prompt
    if (( $+functions[__envmgr_hook] )); then __envmgr_hook; fi
  fi
  local file profile="${ENVMGR_PROFILE:-}" server="${ENVMGR_CONFIG_SERVER:-}" access="" rest=""
  if [ -z "$server" ] && [ -n "${ENVMGR_CONFIG_URL:-}" ]; then
    server=env-url
  elif [ -z "$server" ]; then
    file="${ENVMGR_HOME:-$__envmgr_prompt_home}/config-server.current"
    if [ -f "$file" ]; then
      { IFS=$' \t\r\n' read -r server access rest < "$file"; } 2>/dev/null || true
    fi
  fi
  profile="${profile//[!ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]/}"
  server="${server//[!ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]/}"
  local mark='%{%}%{%}'
  local text="${profile:+envmgr:$profile}"
  if [[ -n "$server" ]]; then
    text+="${text:+ }"
    if [[ "$access" == write ]]; then
      text+="%F{red}cfg:$server!%f"
    else
      text+="cfg:$server"
    fi
  fi
  # A "!" is doubled where the shell gives it a meaning (PROMPT_BANG).
  if [[ -n "$bang" ]]; then text="${text//'!'/!!}"; fi
  local base="${(S)${RPROMPT-}//"$mark"*"$mark"/}"
  if [[ -n "$text" ]]; then
    base+="$mark${base:+ }$text$mark"
  fi
  typeset -g RPROMPT="$base"
  return $ret
}
autoload -Uz add-zsh-hook
add-zsh-hook precmd __envmgr_prompt
fi

if (( $+commands[envmgr] )); then
  # The completion script is cached and written again only when the envmgr
  # binary is newer than the cached file.
  () {
    emulate -L zsh
    local dir="${ZSH_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/envmgr}/completions"
    local file="$dir/_envmgr" tmp="$dir/_envmgr.$$"
    if [[ ! -s $file || $commands[envmgr] -nt $file ]]; then
      {
        command mkdir -p -- "$dir" &&
          command envmgr completion zsh >| "$tmp" &&
          [[ "$(<$tmp)" == '#compdef'* ]] &&
          command mv -f -- "$tmp" "$file"
        command rm -f -- "$tmp"
      } 2>/dev/null
    fi
    [[ -s $file ]] || return 0
    (( ${fpath[(Ie)$dir]} )) || fpath=("$dir" $fpath)
    if (( $+functions[compdef] )); then
      autoload -Uz _envmgr
      compdef _envmgr envmgr
    fi
  }

  if zstyle -t ':omz:plugins:envmgr' hook; then
    # Only evaluated: nothing is written to your files.
    __envmgr_code="$(command envmgr hook zsh 2>/dev/null)" &&
      [[ $__envmgr_code == '# envmgr hook (zsh)'* ]] &&
      eval "$__envmgr_code"
    unset __envmgr_code
  fi

  if zstyle -t ':omz:plugins:envmgr' aliases; then
    alias em=envmgr
    # A program cannot change the shell that runs it, so its output is
    # evaluated; anything that is not shell code (--help) is only printed.
    function __envmgr_eval {
      local __envmgr_code
      __envmgr_code="$(command envmgr "$@" --shell zsh)" || return
      if [[ $__envmgr_code == (export|unset)' '* ]]; then
        eval "$__envmgr_code"
      elif [[ -n $__envmgr_code ]]; then
        print -r -- "$__envmgr_code"
      fi
    }
    function emu { __envmgr_eval use "$@" }
    function emd { __envmgr_eval deactivate "$@" }
  fi
fi
