# Section 1: profiles and shells.
export ENVMGR_HOME=$(mktemp -d)

t_list() {
  envmgr set dev MY_API_URL https://dev.lab
  envmgr set test1 MY_API_URL https://t1.lab
  out=$(envmgr list)
  has "$out" dev
  has "$out" test1
}
t_switch_bash() {
  export MY_API_URL=orig
  eval "$(envmgr use dev --shell bash)"
  eq "$MY_API_URL" https://dev.lab
  eval "$(envmgr use test1 --shell bash)"
  eq "$MY_API_URL" https://t1.lab
  eval "$(envmgr deactivate --shell bash)"
  eq "$MY_API_URL" orig
}
t_switch_zsh() {
  out=$(MY_API_URL=orig zsh -fc '
    eval "$(envmgr use dev --shell zsh)"; print -r -- $MY_API_URL
    eval "$(envmgr use test1 --shell zsh)"; print -r -- $MY_API_URL
    eval "$(envmgr deactivate --shell zsh)"; print -r -- $MY_API_URL')
  eq "$out" $'https://dev.lab\nhttps://t1.lab\norig'
}
t_switch_fish() {
  out=$(MY_API_URL=orig fish --no-config -c '
    envmgr use dev --shell fish | source; echo $MY_API_URL
    envmgr use test1 --shell fish | source; echo $MY_API_URL
    envmgr deactivate --shell fish | source; echo $MY_API_URL')
  eq "$out" $'https://dev.lab\nhttps://t1.lab\norig'
}
t_quoting() {
  local want=$'a b \'q\' "d" $(id) `id` ; & \\ \n ç' got
  envmgr set quoting V "$want"
  got=$(eval "$(envmgr use quoting --shell bash)"; printf %s "$V")
  eq "$got" "$want"
  got=$(zsh -fc 'eval "$(envmgr use quoting --shell zsh)"; print -rn -- $V')
  eq "$got" "$want"
  got=$(fish --no-config -c 'envmgr use quoting --shell fish | source; printf %s $V')
  eq "$got" "$want"
}
t_run() {
  eq "$(envmgr run dev -- printenv MY_API_URL)" https://dev.lab
  rc=0; envmgr run dev -- sh -c 'exit 7' || rc=$?
  eq "$rc" 7
  eq "${MY_API_URL:-unset}" unset
}
t_mask() {
  hasnt "$(envmgr profile show dev)" https://dev.lab
  has "$(envmgr profile show dev --reveal)" https://dev.lab
}
t_refused() {
  rc=0; out=$(envmgr use nope --shell bash 2>/dev/null) || rc=$?
  eq "$rc" 1
  eq "$out" ""
  refuses envmgr set dev ENVMGR_X 1
  refuses envmgr set ../x A 1
}
t_remove() {
  envmgr unset dev MY_API_URL
  hasnt "$(envmgr profile show dev)" MY_API_URL
  envmgr profile delete test1
  hasnt "$(envmgr list)" test1
}
t_isolated_home() {
  eq "$(ENVMGR_HOME=$(mktemp -d) envmgr list)" ""
}

t 1.1 t_list "set and list"
t 1.2 t_switch_bash "use, switch, deactivate in bash"
t 1.3z t_switch_zsh "use, switch, deactivate in zsh"
t 1.3f t_switch_fish "use, switch, deactivate in fish"
t 1.4 t_quoting "hostile values are kept byte for byte and not executed"
t 1.5 t_run "run: variables, exit code, shell unchanged"
t 1.6 t_mask "show masks, --reveal prints"
t 1.7 t_refused "unknown profile, reserved name, bad profile name"
t 1.8 t_remove "unset and delete"
t 1.9 t_isolated_home "another ENVMGR_HOME sees nothing"
