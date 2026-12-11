package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// C10 #4: when the stored inventory cannot be read, the profile list and a
// profile's page answer 500 "internal error", as a machine's inventory page
// does, and the cause goes to the hub operator's log. Before the fix the
// list answered 200 with no profiles and the page 404 "profile not found",
// and nothing was logged. A hub with no inventory yet still lists nothing.
func TestC10cwProfileReadsReportInventoryErrors(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	rec := hdlDo(t, e.handler, http.MethodGet, "/api/v1/profiles", e.sess, "", nil)
	hdlWant(t, "the list before any inventory", rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"profiles":[]`) {
		t.Fatalf("the list before any inventory: %s", rec.Body.String())
	}
	if err := e.state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "dev", VarNames: []string{"API_URL"}}},
	}); err != nil {
		t.Fatal(err)
	}
	hdlWant(t, "the profile page", hdlDo(t, e.handler, http.MethodGet, "/api/v1/profiles/dev", e.sess, "", nil), http.StatusOK)

	if err := os.WriteFile(filepath.Join(e.state.Dir(), "inventory.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/profiles", "/api/v1/profiles/dev"} {
		rec := hdlDo(t, e.handler, http.MethodGet, path, e.sess, "", nil)
		hdlWant(t, path+" with an unreadable inventory", rec, http.StatusInternalServerError)
		if got := hdlErrorText(t, rec); got != "internal error" {
			t.Fatalf("%s answered %q", path, got)
		}
	}
	if n := strings.Count(e.webLog.String(), "inventory read"); n != 2 {
		t.Fatalf("%d inventory read errors logged, want 2", n)
	}
}
