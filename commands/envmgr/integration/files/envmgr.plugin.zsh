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

@INFO@
if zstyle -t ':omz:plugins:envmgr' rprompt; then
@RPROMPT@fi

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
