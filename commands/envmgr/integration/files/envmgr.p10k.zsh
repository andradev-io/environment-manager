# envmgr segment for Powerlevel10k (printed by: envmgr integration print powerlevel10k)
#
# 1. Save this file, e.g. as ~/.envmgr.p10k.zsh.
# 2. In ~/.zshrc, after ~/.p10k.zsh is loaded: source ~/.envmgr.p10k.zsh
# 3. In ~/.p10k.zsh add envmgr to POWERLEVEL9K_LEFT_PROMPT_ELEMENTS or
#    POWERLEVEL9K_RIGHT_PROMPT_ELEMENTS.
#
# It starts no program. "!" and red mark write access; the colors can be changed
# with POWERLEVEL9K_ENVMGR_FOREGROUND and POWERLEVEL9K_ENVMGR_WRITE_FOREGROUND.
# There is deliberately no instant_prompt_envmgr: the instant prompt is cached
# and could show the profile of an earlier shell.

@SETHOME@
__envmgr_p10k_read() {
  emulate -L zsh
@READ@  reply=("$profile" "$server" "$access")
}
prompt_envmgr() {
  local -a reply
  __envmgr_p10k_read
  if [[ -n "${reply[1]}" ]]; then
    p10k segment -f yellow -t "envmgr:${reply[1]}"
  fi
  if [[ -n "${reply[2]}" ]]; then
    if [[ "${reply[3]}" == write ]]; then
      p10k segment -s WRITE -f red -t "cfg:${reply[2]}!"
    else
      p10k segment -f yellow -t "cfg:${reply[2]}"
    fi
  fi
}
