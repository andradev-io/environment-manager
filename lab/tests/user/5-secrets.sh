# Section 5: gopass, in a temporary HOME with fake values. Opt-in (run.sh --gopass): a real gopass runs.
export HOME=$(mktemp -d)
export ENVMGR_HOME=$HOME/envmgr
export GOPASS_HOMEDIR=$HOME/gopass GNUPGHOME=$HOME/gnupg
mkdir -m 700 "$GNUPGHOME"
value=fake-lab-secret-value

t_no_store() { has "$(refuses envmgr secrets status)" store; }
t_setup() {
  LAB_GOPASS_EMAIL=lab@example.invalid lab-provision
  printf '%s\n' "$value" | gopass insert -f lab/api-key
  envmgr secrets status
}
t_ref() {
  envmgr secrets ref dev API_KEY lab/api-key
  out=$(envmgr profile show dev --reveal)
  has "$out" lab/api-key
  hasnt "$out" "$value"
  eq "$(envmgr run dev -- printenv API_KEY)" "$value"
}
t_missing() {
  envmgr secrets check dev --decrypt
  gopass rm -f lab/api-key
  has "$(refuses envmgr secrets check dev)" MISSING
  rc=0; out=$(envmgr use dev --shell bash 2>/dev/null) || rc=$?
  eq "$rc" 1
  eq "$out" ""
}
t_not_on_disk() { refuses grep -rF -- "$value" "$ENVMGR_HOME"; }

t 5.1 t_no_store "status without a store"
t 5.2 t_setup "lab-provision creates a store"
t 5.3 t_ref "a reference resolves and is never shown"
t 5.4 t_missing "a removed secret is MISSING and use prints nothing"
t 5.6 t_not_on_disk "the value is not in the envmgr home"
gpgconf --kill all >/dev/null 2>&1
