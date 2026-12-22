# Section 7b: API tokens and webhooks, with curl on the server.
api='https://127.0.0.1:7780/api/v1'
# call <token> <method> <path> [body] [extra curl args]: prints the body, then the status on the last line.
call() {
  local tok=$1 m=$2 p=$3 body=${4:-}
  s "curl -sk -X $m -H 'Authorization: Bearer $tok' ${body:+-H 'Content-Type: application/json' --data '$body'} ${5:-} -w '\n%{http_code}' $api$p"
}
code() { call "$@" | tail -n 1; }
token() { s "envmgr parent token create --name $1 --scope $2 --expires 1d 2>/dev/null"; }
setv='/machines/laptop/profiles/e2e-api/set'

t_token() {
  ro=$(token e2e-ro read)
  has "$ro" envmgr_
  s "printf %s '$ro' >/tmp/e2e-ro"
  eq "$(code "$ro" GET /machines)" 200
}
t_scopes() {
  ro=$(s 'cat /tmp/e2e-ro')
  eq "$(code "$ro" POST "$setv" '{"variable":"A","value":"1"}')" 403
  eq "$(code "$ro" POST /profiles/e2e-api/reveal '{"machine":"laptop","variable":"A","totpCode":"000000"}')" 403
}
t_write() {
  rw=$(token e2e-rw profiles:write)
  s "printf %s '$rw' >/tmp/e2e-rw"
  eq "$(code "$rw" POST "$setv" '{"variable":"A","value":"api-value"}')" 200
  has "$(u 'envmgr profile show e2e-api --reveal')" api-value
  audit=$(s 'cat /data/parent/audit*.jsonl')
  has "$audit" e2e-rw
  hasnt "$audit" api-value
}
t_idempotency() {
  rw=$(s 'cat /tmp/e2e-rw')
  key="-H 'Idempotency-Key: e2e-1'"
  eq "$(code "$rw" POST "$setv" '{"variable":"B","value":"1"}' "$key")" 200
  out=$(call "$rw" POST "$setv" '{"variable":"B","value":"1"}' "$key -i")
  has "${out,,}" "idempotency-replayed"
  eq "$(code "$rw" POST "$setv" '{"variable":"B","value":"2"}' "$key")" 409
}
t_revoke() {
  ro=$(s 'cat /tmp/e2e-ro')
  s 'envmgr parent token revoke e2e-ro'
  eq "$(code "$ro" GET /machines)" 401
}
hook_start() {
  sd 'exec perl -MIO::Socket::INET -e '\''$|=1; $s=IO::Socket::INET->new(LocalAddr=>"127.0.0.1:9999",Listen=>20,ReuseAddr=>1) or die; while($c=$s->accept){ $n=0; $sig=""; while(<$c>){ $n=$1 if /^content-length:\s*(\d+)/i; $sig=$1 if /^x-envmgr-signature:\s*(\S+)/i; last if /^\r?\n$/ } read($c,$b,$n); print "$sig|$b\n"; print $c "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n"; close $c }'\'' >/tmp/hook.log'
}
hook_stop() { s 'pkill -f "[I]O::Socket::INET" || true'; }
t_webhook() {
  : "${HOOK_SKIP:=}"
  s ': >/tmp/hook.log'
  hook_start
  secret=$(s 'envmgr parent webhook add --name e2e --url http://127.0.0.1:9999/hook --event profile.changed 2>/dev/null')
  s "printf %s '$secret' >/tmp/e2e-secret"
  rw=$(s 'cat /tmp/e2e-rw')
  eq "$(code "$rw" POST "$setv" '{"variable":"HOOKED","value":"webhook-must-not-carry-this"}')" 200
  within 20 s 'test -s /tmp/hook.log'
  log=$(s 'head -n 1 /tmp/hook.log')
  has "$log" '"variable":"HOOKED"'
  hasnt "$log" webhook-must-not-carry-this
  s 'IFS="|" read -r sig body </tmp/hook.log; t=${sig#t=}; t=${t%%,*}; want=${sig##*v1=}
     got=$(printf "%s.%s" "$t" "$body" | openssl dgst -sha256 -hmac "$(cat /tmp/e2e-secret)" | awk "{print \$NF}"); test "$got" = "$want"'
}
t_retry() {
  hook_stop
  s ': >/tmp/hook.log'
  rw=$(s 'cat /tmp/e2e-rw')
  eq "$(code "$rw" POST "$setv" '{"variable":"LATER","value":"1"}')" 200
  sleep 3
  hook_start
  within 90 s 'grep -q LATER /tmp/hook.log'
  hook_stop
}
t_bad_url() { refuses s 'envmgr parent webhook add --name e2e-bad --url http://server:9999/x --event profile.changed'; }
t_cleanup() {
  s 'envmgr parent token revoke e2e-rw
     for id in $(envmgr parent webhook list --json | jq -r ".. | objects | select(.name == \"e2e\") | .id"); do envmgr parent webhook remove "$id"; done
     envmgr parent delete laptop e2e-api; rm -f /tmp/e2e-* /tmp/hook.log'
}

t 7.13 t_token "a read token lists machines"
t 7.14 t_scopes "a read token cannot write or reveal"
t 7.15 t_write "a write token writes; audit has the name, not the value"
t 7.16 t_idempotency "Idempotency-Key: replay, then 409"
t 7.17 t_revoke "a revoked token is refused"
t 7.18 t_webhook "signed delivery with names and no values"
t 7.19 t_retry "delivery retried while the receiver is down"
t 7.20 t_bad_url "plain http to another host is refused"
t 7.x t_cleanup "remove the test tokens, webhook and profile"
