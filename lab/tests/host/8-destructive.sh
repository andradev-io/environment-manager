# Section 8: revoke, leave, lockout, restart. Leaves lockouts behind: always last. 8.4 is a browser test.
online() { s "envmgr parent agents | awk '\$1==\"laptop\" && \$NF==\"yes\"{f=1} END{exit !f}'"; }

t_revoke() {
  s 'envmgr parent revoke laptop'
  within 20 u '! pgrep -f "[e]nvmgr agent run"'
  hasnt "$(s 'envmgr parent agents')" laptop
}
t_rejoin() {
  s 'lab-invite'
  u 'lab-join'
  within 30 online
}
t_leave() {
  u 'envmgr agent leave'
  refuses u 'envmgr agent status'
  s 'envmgr parent revoke laptop >/dev/null 2>&1 || true; lab-invite'
  u 'lab-join'
  within 30 online
}
t_token_lockout() {
  bad=envmgr_0000000000000000000000000000000000000000000000000000000000000000
  out=$(s "for i in \$(seq 1 12); do curl -sk -o /dev/null -w '%{http_code} ' -H 'Authorization: Bearer $bad' https://127.0.0.1:7780/api/v1/machines; done")
  has "$out" 429
}
t_keep() {
  u 'envmgr set e2e-keep A 1'
  compose down
  compose up -d
  within 120 u 'test -f /tmp/lab-ready'
  has "$(u 'envmgr list')" e2e-keep
  within 30 online
  u 'envmgr profile delete e2e-keep'
}

t 8.1 t_revoke "a revoked agent stops"
t 8.2 t_rejoin "lab-invite and lab-join bring it back"
t 8.3 t_leave "agent leave, then join again"
t 8.5 t_token_lockout "bad bearer tokens are locked out"
t 8.6 t_keep "down and up keeps profiles and binding"
