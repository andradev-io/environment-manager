package web

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// C10 #3: a reveal whose TOTP code was accepted (and so spent), but whose
// inventory read then fails, answers 500 "internal error" and leaves its
// audit line like every other attempt past the TOTP check. Before the fix
// it answered 500 and wrote no audit line.
func TestC10cwRevealInventoryErrorAudited(t *testing.T) {
	e := newHostsEnv(t)
	if err := os.WriteFile(filepath.Join(e.state.Dir(), "inventory.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/profiles/dev/reveal", e.sess, "",
		map[string]string{"machine": "kid", "variable": "API_URL", "totpCode": e.code(t)})
	hdlWant(t, "a reveal with an unreadable inventory", rec, http.StatusInternalServerError)
	if got := hdlErrorText(t, rec); got != "internal error" {
		t.Fatalf("answered %q", got)
	}
	entries := hdlAuditEntries(t, e.state.Dir())
	if len(entries) != 1 {
		t.Fatalf("%d audit lines, want 1", len(entries))
	}
	got := entries[0]
	if got.Op != "profiles.reveal" || got.Machine != "kid" || got.Profile != "dev" || got.Variable != "API_URL" ||
		got.Result != "error" || got.Error != "internal error" || got.Who != "admin" {
		t.Fatalf("reveal entry %+v", got)
	}
}
