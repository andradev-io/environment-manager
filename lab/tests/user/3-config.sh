# Section 3: profiles from the config server. 3.4 (web edit) is a browser test; 3.5 (server down) is in run.sh.
export ENVMGR_HOME=$(mktemp -d)
key=$(cat /lab/share/config-api-key)

t_login() {
  envmgr config login demo-app/dev </lab/share/config-api-key
  envmgr config login demo-app/stg </lab/share/config-api-key
  envmgr profile add cfg --from-config demo-app/dev
  envmgr profile add cfgs --from-config demo-app/stg
}
t_merge() {
  eval "$(envmgr use cfg --shell bash)"
  eq "$APP_NAME" demo-app
  eq "$MY_API_URL" https://api.dev.example.invalid
  eq "$DB__HOST" db.dev.example.invalid
  eq "$DB__PORT" 5432
  eval "$(envmgr use cfgs --shell bash)"
  eq "$MY_API_URL" https://api.stg.example.invalid
  eval "$(envmgr deactivate --shell bash)"
  eq "${APP_NAME:-unset}" unset
}
t_override() {
  envmgr set cfg MY_API_URL local-override
  eq "$(envmgr run cfg -- printenv MY_API_URL)" local-override
  envmgr unset cfg MY_API_URL
}
t_wrong_key() {
  rc=0; out=$(ENVMGR_CONFIG_API_KEY=wrong-key envmgr use cfg --shell bash 2>/dev/null) || rc=$?
  eq "$rc" 1
  eq "$out" ""
}
t_http() {
  has "$(refuses envmgr profile add x --from-config demo-app/dev --server http://config-server-api:8080)" "use https"
}
t_forbidden() {
  envmgr config login demo-app/prod </lab/share/config-api-key
  out=$(refuses envmgr profile add p --from-config demo-app/prod)
  has "$out" 403
  hasnt "$out" "$key"
  envmgr profile delete p
  envmgr config logout demo-app/prod
}
t_logout() {
  envmgr config logout demo-app/stg
  refuses envmgr use cfgs --shell bash
}
t_no_key_on_disk() { refuses grep -rF -- "$key" "$ENVMGR_HOME"; }

t 3.1 t_login "config login and profile add --from-config"
t 3.2 t_merge "default and environment files are merged"
t 3.3 t_override "a variable set locally wins"
t 3.6 t_wrong_key "a wrong key exits 1 with no code"
t 3.7 t_http "plain http to a remote server is refused"
t 3.8 t_forbidden "an app/env outside the key is refused without printing the key"
t 3.9 t_logout "after logout the profile cannot be used"
t 3.10 t_no_key_on_disk "the API key is not in the envmgr home"
envmgr config logout demo-app/dev >/dev/null 2>&1
