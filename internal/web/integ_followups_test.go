package web

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// A grant removal that took effect while the machine's stored inventory
// could not be dropped is reported as done (200, audited ok), not as a 500:
// the hub refuses the capability from then on either way.
func TestIntegGrantRemovalWithLeftoverInventory(t *testing.T) {
	e := newHostsEnv(t, remote.CapInventory)
	if err := os.WriteFile(filepath.Join(e.state.Dir(), "inventory.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/kid/grants/inventory", e.sess, "",
		map[string]string{"totpCode": e.code(t)})
	hdlWant(t, "grant removal with a broken inventory file", rec, http.StatusOK)
	a, err := e.state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	if remote.HasCap(a.Caps, remote.CapInventory) {
		t.Fatalf("the inventory grant is still held: %v", a.Caps)
	}
	last := hdlLastEntry(t, e.state.Dir())
	if last.Op != "grants.remove" || last.Target != remote.CapInventory || last.Result != "ok" {
		t.Fatalf("audit entry %+v", last)
	}
}

// An unknown scope is refused before the TOTP re-check, so the admin's code
// is not used up by a typo: the same code still creates the token right after.
func TestIntegTokenScopeTypoKeepsTOTPStep(t *testing.T) {
	e := newHostsEnv(t)
	code := e.code(t)
	rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "",
		map[string]any{"name": "ci", "scopes": []string{"raed"}, "expires": "30d", "totp": code})
	hdlWant(t, "create with an unknown scope", rec, http.StatusBadRequest)
	rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "",
		map[string]any{"name": "ci", "scopes": []string{"read"}, "expires": "30d", "totp": code})
	if rec.Code == http.StatusUnauthorized && e.code(t) != code {
		// The 30-second step advanced between the two requests; the code
		// is simply stale, not spent. Retry once with the new step.
		e.freshSession(t)
		rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "",
			map[string]any{"name": "ci", "scopes": []string{"read"}, "expires": "30d", "totp": e.code(t)})
	}
	hdlWant(t, "create with the same code after the typo", rec, http.StatusCreated)
}
