# Section 6: parent and child. Runs on the host; u and s run a script in the user machine and on the server.
rshow() { s "envmgr parent show laptop $1 --reveal"; }

t_agents() { has "$(s 'envmgr parent agents')" laptop; }
t_remote_profile() {
  s 'envmgr parent set laptop e2e-p1 A from-parent'
  has "$(u 'envmgr profile show e2e-p1 --reveal')" from-parent
  hasnt "$(s 'envmgr parent show laptop e2e-p1')" from-parent
  has "$(rshow e2e-p1)" from-parent
  s 'envmgr parent unset laptop e2e-p1 A'
  hasnt "$(u 'envmgr profile show e2e-p1 --reveal')" from-parent
  s 'envmgr parent delete laptop e2e-p1'
  hasnt "$(u 'envmgr list')" e2e-p1
}
t_push_pull() {
  s 'envmgr set e2e-srv B pushed && envmgr parent push laptop e2e-srv && envmgr profile delete e2e-srv'
  has "$(u 'envmgr profile show e2e-srv --reveal')" pushed
  s 'envmgr parent pull laptop e2e-srv'
  has "$(s 'envmgr profile show e2e-srv --reveal')" pushed
  s 'envmgr parent delete laptop e2e-srv; envmgr profile delete e2e-srv'
}
t_remote_hosts() {
  outside="sed '/^# BEGIN envmgr/,/^# END envmgr/d' \"\$ENVMGR_HOSTS_FILE\" | sed '/^\$/d'"
  before=$(u "$outside")
  s 'envmgr parent hosts laptop add 10.0.0.9 db.lab.test'
  has "$(u 'cat "$ENVMGR_HOSTS_FILE"')" db.lab.test
  has "$(s 'envmgr parent hosts laptop list')" db.lab.test
  s 'envmgr parent hosts laptop group disable default'
  s 'envmgr parent hosts laptop group enable default'
  u 'envmgr profile hosts add e2e-h 127.0.0.1 remote.lab.test'
  s 'envmgr parent hosts laptop apply-profile e2e-h'
  has "$(u 'cat "$ENVMGR_HOSTS_FILE"')" remote.lab.test
  s 'envmgr parent hosts laptop unapply'
  s 'envmgr parent hosts laptop remove db.lab.test'
  hasnt "$(u 'cat "$ENVMGR_HOSTS_FILE"')" lab.test
  eq "$(u "$outside")" "$before"
  u 'envmgr profile delete e2e-h'
}
t_inventory() {
  u 'envmgr set e2e-inv SECRETISH inventory-must-not-carry-this'
  sleep 2
  out=$(s 'envmgr parent inventory laptop --json')
  hasnt "$out" inventory-must-not-carry-this
  has "$out" laptop
  u 'envmgr profile delete e2e-inv'
}
child2='ENVMGR_HOME=$HOME/lab/child2 envmgr'
t_read_only() {
  code=$(s 'envmgr parent invite --name child2 --read-only --addr-public server:7777' | awk '{print $3}')
  u "$child2 join '$code' --no-run"
  ud "exec env ENVMGR_HOME=\$HOME/lab/child2 envmgr agent run"
  within 20 s "envmgr parent profiles child2"
  refuses s 'envmgr parent set child2 x A 1'
  u 'pkill -f "[e]nvmgr agent run" -n; true'
  s 'envmgr parent revoke child2'
}
t_bad_codes() {
  code=$(s 'envmgr parent invite --name child3 --expires 2s --addr-public server:7777' | awk '{print $3}')
  sleep 3
  refuses u "ENVMGR_HOME=\$(mktemp -d) envmgr join '$code' --no-run"
  code=$(s 'envmgr parent invite --name child4 --addr-public server:7777' | awk '{print $3}')
  s 'envmgr parent cancel child4'
  refuses u "ENVMGR_HOME=\$(mktemp -d) envmgr join '$code' --no-run"
}
t_rejoin_refused() {
  code=$(s 'envmgr parent invite --name child5 --addr-public server:7777' | awk '{print $3}')
  refuses u "envmgr join '$code' --no-run"
  s 'envmgr parent cancel child5'
}
t_restart_server() {
  compose restart server
  within 60 s "envmgr parent agents | awk '\$1==\"laptop\" && \$NF==\"yes\"{f=1} END{exit !f}'"
}
t_restart_user() {
  u 'rm -f /tmp/lab-ready'
  compose restart user
  within 90 u 'test -f /tmp/lab-ready'
  within 30 u 'lab-check'
  eq "$(s 'envmgr parent agents' | grep -c '^laptop')" 1
}

t 6.1 t_agents "laptop is listed"
t 6.2 t_remote_profile "parent set, show, unset, delete"
t 6.3 t_push_pull "parent push and pull"
t 6.4 t_remote_hosts "parent hosts touches only the managed block"
t 6.5 t_inventory "inventory carries no values"
t_applied() {
  u 'envmgr profile hosts add e2e-a 127.0.0.1 applied.lab.test'
  s 'envmgr parent hosts laptop apply-profile e2e-a'
  rc=0
  within 10 s "envmgr parent inventory laptop --json | jq -e '.hosts.appliedProfile == \"e2e-a\"'" || rc=$?
  s 'envmgr parent hosts laptop unapply'
  u 'envmgr profile delete e2e-a'
  return $rc
}
t 6.5b t_applied "the inventory names the applied profile"
t 6.6 t_read_only "a read-only child refuses writes"
t 6.7 t_bad_codes "expired and cancelled join codes are refused"
t 6.8 t_rejoin_refused "join on a bound machine needs --force"
t 6.9 t_restart_server "after a server restart the laptop reconnects"
t 6.10 t_restart_user "after a user restart no second enrollment"
