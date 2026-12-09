package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// C10 #8: a child refuses a profile that exists but cannot be read with the
// same code as one with secret references (it fails closed). The answer,
// and the audit line of a profile job, now carry the child's own words
// ("... cannot be read ..."), so the admin is not sent to look for
// references that do not exist. Before the fix every one of these answered
// (and audited) the hub's fixed "profile has secret references" text.
func TestC10cwUnreadableProfileNotReportedAsReferences(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	dir := filepath.Join(e.childDir, "profiles")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	damaged := filepath.Join(dir, "dev.json")
	if err := os.WriteFile(damaged, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The stored inventory still lists dev without references, as it did
	// before the file was damaged (a reveal needs it listed).
	if err := e.state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "dev", VarNames: []string{"API_URL"}}},
	}); err != nil {
		t.Fatal(err)
	}
	check := func(what string, rec *httptest.ResponseRecorder, op string) {
		t.Helper()
		// Before anything below prints the answer or an audit entry.
		for where, text := range map[string]string{"the answer": rec.Body.String(), "the audit log": hdlAuditRaw(t, e.state.Dir())} {
			if strings.Contains(text, c10cwValue) {
				t.Fatalf("%s: the value reached %s", what, where)
			}
		}
		hdlWant(t, what, rec, http.StatusBadRequest)
		if got := hdlErrorText(t, rec); !strings.Contains(got, "cannot be read") || strings.Contains(got, "has secret references") {
			t.Fatalf("%s: answered %q", what, got)
		}
		if op == "" {
			return
		}
		last := hdlLastEntry(t, e.state.Dir())
		if last.Op != op || last.Result != "error" || !strings.Contains(last.Error, "cannot be read") || strings.Contains(last.Error, "has secret references") {
			t.Fatalf("%s: audit entry %+v", what, last)
		}
	}
	const p = "/api/v1/machines/kid/profiles/dev"
	check("a put", hdlDo(t, e.handler, http.MethodPut, p, e.sess, "",
		putProfileRequest{Vars: map[string]string{"API_URL": c10cwValue}}), "profiles.put")
	check("a set", hdlDo(t, e.handler, http.MethodPost, p+"/set", e.sess, "",
		setVarRequest{Variable: "API_URL", Value: c10cwValue}), "profiles.set")
	check("an unset", hdlDo(t, e.handler, http.MethodPost, p+"/unset", e.sess, "",
		unsetVarRequest{Variable: "API_URL"}), "profiles.unset")
	check("a delete", hdlDo(t, e.handler, http.MethodDelete, p, e.sess, "", nil), "profiles.delete")
	check("a reveal", hdlDo(t, e.handler, http.MethodPost, "/api/v1/profiles/dev/reveal", e.sess, "",
		map[string]string{"machine": "kid", "variable": "API_URL", "totpCode": e.code(t)}), "profiles.reveal")
	// A hosts dry run writes no audit line; its answer is checked here, the
	// audit of a refused hosts job in TestC10cwHostsRefusalAuditedWithoutChildText.
	check("a hosts apply dry run", hdlDo(t, e.handler, http.MethodPost, p+"/apply", e.sess, "",
		map[string]any{"dryRun": true}), "")
	if b, err := os.ReadFile(damaged); err != nil || string(b) != "not json" {
		t.Fatalf("the damaged profile file changed (read error: %v)", err)
	}
}
