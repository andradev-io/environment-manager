# Section 3, continued: the config server changes under envmgr. Sourced by run.sh (shell stage) only with
# --config-changes: these cases have NOT been run yet (written 2026-12-22 without a stack). Unverified assumptions:
#   - the config server rereads /app/config-files after a file changes (each case first waits, up to 30 s, until
#     the server itself serves the change, so a failure there names the server, not envmgr);
#   - an API key is revoked with DELETE /api/keys/<id>, <id> being the "id" of the POST /api/keys answer
#     (lab-bootstrap only proves POST /api/keys and its "secret").
# Server side runs in the setup container: it has the config volume (/lab/config), the admin password, curl and jq.
# User side runs envmgr with an envmgr home of its own; keys come from $ENVMGR_CONFIG_API_KEY, which goes to
# $ENVMGR_CONFIG_URL (https://config.lab.test), so the user's stored keys are not touched.
cfgapi=http://config-server-api:8080
cfgbox() { in_box setup "$1"; }
uc() { u "export ENVMGR_HOME=\$HOME/lab/changes ENVMGR_CONFIG_API_KEY=\$(cat /lab/share/config-api-key); $1"; }
# served <app/env> [key]: the server's own answer, read from the setup container.
served() { cfgbox "curl -sS -H \"X-Api-Key: ${2:-\$(cat /lab/share/config-api-key)}\" '$cfgapi/config/$1?format=env'"; }
status_of() { cfgbox "curl -sS -o /dev/null -w '%{http_code}' -H \"X-Api-Key: ${2:-\$(cat /lab/share/config-api-key)}\" '$cfgapi/config/$1?format=env'"; }
served_has() { served "$1" | grep -qF -- "$2"; }
served_hasnt() { ! served "$1" | grep -qF -- "$2"; }
status_is() { [ "$(status_of "$1" "${3:-}")" = "$2" ]; }
# The demo-app files are copied away once and put back after every case that edits them.
cfg_backup() { cfgbox 'test -d /tmp/demo-app.bak || cp -a /lab/config/demo-app /tmp/demo-app.bak'; }
cfg_restore() {
  cfgbox 'rm -rf /lab/config/demo-app && cp -a /tmp/demo-app.bak /lab/config/demo-app && chown -R 1654:1654 /lab/config/demo-app'
}
# cfg_json <file in demo-app> <jq filter>: rewrites the file (owned by the config server's user).
cfg_json() {
  cfgbox "f=/lab/config/demo-app/$1; jq '$2' \"\$f\" >\"\$f.new\" && chown 1654:1654 \"\$f.new\" && mv \"\$f.new\" \"\$f\""
}
cfg_token() {
  cfgbox 'curl -fsS -H "Content-Type: application/json" --data "$(jq -n --arg p "$(cat /lab/admin/config-admin-password)" "{username:\"admin\",password:\$p}")" '"$cfgapi"'/api/auth/login | jq -r .token'
}

t_changes_setup() {
  cfg_backup
  uc 'rm -rf "$ENVMGR_HOME" && envmgr profile add chg --from-config demo-app/dev && envmgr profile add chgs --from-config demo-app/stg'
  eq "$(uc 'envmgr run chg -- printenv MY_API_URL')" https://api.dev.example.invalid
}
t_remote_value_change() {
  trap cfg_restore EXIT
  new=https://api.changed.example.invalid
  cfg_json dev.json ".MY_API_URL = \"$new\""
  within 30 served_has demo-app/dev "$new"
  # A new shell fetches again: it sees the new value without "envmgr use" being run in an old one.
  out=$(uc 'bash -c '\''eval "$(envmgr use chg --shell bash)"; printf %s "$MY_API_URL"'\''')
  eq "$out" "$new"
}
t_remote_key_removed() {
  trap cfg_restore EXIT
  cfg_json dev.json '.LAB_TEMP_KEY = "temporary"'
  within 30 served_has demo-app/dev LAB_TEMP_KEY
  has "$(uc 'envmgr run chg -- env')" LAB_TEMP_KEY=temporary
  cfg_restore
  within 30 served_hasnt demo-app/dev LAB_TEMP_KEY
  hasnt "$(uc 'envmgr run chg -- env')" LAB_TEMP_KEY
}
t_remote_env_removed() {
  trap cfg_restore EXIT
  # chgs was fetched by profile add, so its cached copy exists: it must not be served on 404.
  uc 'envmgr run chgs -- true'
  cfgbox 'mv /lab/config/demo-app/stg.json /tmp/stg.json.removed'
  within 30 status_is demo-app/stg 404
  rc=0
  out=$(uc 'envmgr use chgs --shell bash 2>/tmp/chgs.err') || rc=$?
  err=$(uc 'cat /tmp/chgs.err; rm -f /tmp/chgs.err')
  eq "$rc" 1
  eq "$out" ""
  has "$err" "not found"
  hasnt "$err" "cached copy"
}
t_remote_key_revoked() {
  token=$(cfg_token)
  answer=$(cfgbox "curl -fsS -H 'Authorization: Bearer $token' -H 'Content-Type: application/json' \
    --data '{\"name\":\"envmgr-lab-revoke\",\"apps\":[\"demo-app\"],\"environments\":[\"dev\"],\"permission\":\"read\"}' \
    $cfgapi/api/keys | jq -r '(.secret // \"\") + \" \" + (.key.id // \"\" | tostring)'")
  read -r secret id <<<"$answer"
  if [ -z "$secret" ] || [ -z "${id:-}" ]; then echo "no secret or id in the POST /api/keys answer"; return 1; fi
  # With the new key the profile works (and its cache is refreshed).
  has "$(uc "ENVMGR_CONFIG_API_KEY='$secret' envmgr run chg -- printenv MY_API_URL")" api.dev.example.invalid
  cfgbox "curl -fsS -X DELETE -H 'Authorization: Bearer $token' $cfgapi/api/keys/$id"
  within 30 status_is demo-app/dev 401 "$secret" || within 5 status_is demo-app/dev 403 "$secret"
  rc=0
  out=$(uc "ENVMGR_CONFIG_API_KEY='$secret' envmgr use chg --shell bash 2>/tmp/chg.err") || rc=$?
  err=$(uc 'cat /tmp/chg.err; rm -f /tmp/chg.err')
  eq "$rc" 1
  eq "$out" ""
  has "$err" "rejected the API key"
  hasnt "$err" "cached copy"
  hasnt "$err" "$secret"
}
t_changes_cleanup() { cfg_restore; uc 'rm -rf "$ENVMGR_HOME"'; cfgbox 'rm -rf /tmp/demo-app.bak /tmp/stg.json.removed'; }

t 3.11a t_changes_setup "config changes: profiles on demo-app/dev and stg"
t 3.11 t_remote_value_change "a value changed on the server reaches a new shell"
t 3.12 t_remote_key_removed "a key removed on the server is gone from the next activation"
t 3.13 t_remote_env_removed "a removed environment fails with 404 and never serves the cache"
t 3.14 t_remote_key_revoked "a revoked key fails and never serves the cache"
t 3.11z t_changes_cleanup "config changes: put the demo files back"
