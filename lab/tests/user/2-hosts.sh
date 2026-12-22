# Section 2: hosts entries, on a copy of the hosts file.
export ENVMGR_HOME=$(mktemp -d)
export ENVMGR_HOSTS_FILE=$(mktemp)
cp /etc/hosts "$ENVMGR_HOSTS_FILE"
orig=$(mktemp); cp /etc/hosts "$orig"
outside() { sed '/^# BEGIN envmgr/,/^# END envmgr/d' "$ENVMGR_HOSTS_FILE"; }
block() { sed -n '/^# BEGIN envmgr/,/^# END envmgr/p' "$ENVMGR_HOSTS_FILE"; }

t_dry() {
  before=$(cat "$ENVMGR_HOSTS_FILE")
  has "$(envmgr hosts add 10.0.0.5 api.lab.test --dry-run 2>&1)" api.lab.test
  eq "$(cat "$ENVMGR_HOSTS_FILE")" "$before"
}
t_add() {
  envmgr hosts add 10.0.0.5 api.lab.test
  has "$(block)" "api.lab.test"
  eq "$(outside | sed '/^$/d')" "$(sed '/^$/d' "$orig")"
}
t_group() {
  envmgr hosts group disable default
  has "$(block | grep api.lab.test)" "#"
  envmgr hosts group enable default
  hasnt "$(block | grep api.lab.test)" "#"
  envmgr hosts remove api.lab.test
  hasnt "$(cat "$ENVMGR_HOSTS_FILE")" api.lab.test
}
t_profile() {
  envmgr profile hosts add dev 127.0.0.1 dev.lab.test
  eval "$(envmgr use dev --hosts --shell bash)"
  has "$(block)" dev.lab.test
  has "$(envmgr hosts applied)" dev
  eval "$(envmgr deactivate --hosts --shell bash)"
  hasnt "$(cat "$ENVMGR_HOSTS_FILE")" dev.lab.test
}
t_restore() {
  envmgr hosts add 10.0.0.6 keep.lab.test
  want=$(cat "$ENVMGR_HOSTS_FILE")
  envmgr hosts add 10.0.0.7 later.lab.test
  has "$(envmgr hosts restore --list)" envmgr
  envmgr hosts restore
  eq "$(cat "$ENVMGR_HOSTS_FILE")" "$want"
}
t_critical() { refuses envmgr hosts add 10.0.0.1 localhost; }

t 2.1 t_dry "add --dry-run writes nothing"
t 2.2 t_add "add changes only the managed block"
t 2.3 t_group "disable, enable, remove"
t 2.4 t_profile "profile hosts: use --hosts, applied, deactivate --hosts"
t 2.5 t_restore "restore brings back the previous file"
t 2.6 t_critical "localhost is refused"
