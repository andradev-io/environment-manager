package web

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// C10 fix round, package ct: the template store (templates.json) and the
// template routes.

// c10ctTemplateValue is the value of every template written here; it must
// never reach an answer or the audit log.
const c10ctTemplateValue = "c10ct-template-value-never-echoed"

// c10ctNoTemplateValue fails when c10ctTemplateValue reached the audit log
// or one of the answers.
func c10ctNoTemplateValue(t *testing.T, parent string, answers ...string) {
	t.Helper()
	if strings.Contains(hdlAuditRaw(t, parent), c10ctTemplateValue) {
		t.Fatal("a template value reached the audit log")
	}
	for _, a := range answers {
		if strings.Contains(a, c10ctTemplateValue) {
			t.Fatal("a template value reached an answer")
		}
	}
}

// L1: a template create while templates.json cannot be read (invalid JSON,
// or a folder in its place) answers a generic 500, writes one "error" line
// as the admin, and leaves the file as it was: it never replaces a store it
// could not read with one that holds only the new template.
func TestC10TemplateCreateWithBrokenStore(t *testing.T) {
	cases := []struct {
		what    string
		breakIt func(t *testing.T, path string)
		same    func(t *testing.T, path string) bool
	}{
		{"invalid JSON", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, path string) bool {
			b, err := os.ReadFile(path)
			return err == nil && bytes.Equal(b, []byte("not json"))
		}},
		{"a folder in its place", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		}},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			e := newPhaseCEnv(t)
			path := filepath.Join(e.parent, "templates.json")
			c.breakIt(t, path)
			rec := e.req(t, http.MethodPut, "/api/v1/templates/fresh?create=1", authFull,
				map[string]any{"vars": map[string]any{"API_URL": c10ctTemplateValue}})
			if rec.Code != http.StatusInternalServerError || rec.Body.String() != `{"error":"internal error"}`+"\n" {
				t.Fatalf("create: %d %s, want 500 internal error", rec.Code, rec.Body.String())
			}
			entries := hdlAuditEntries(t, e.parent)
			if len(entries) != 1 {
				t.Fatalf("%d audit lines, want 1: %+v", len(entries), entries)
			}
			if got := entries[0]; got.Op != "templates.create" || got.Target != "fresh" || got.Result != "error" ||
				got.Error != "internal error" || got.Who != "admin" {
				t.Fatalf("audit line %+v", got)
			}
			if !c.same(t, path) {
				t.Fatal("the create replaced the templates file it could not read")
			}
			c10ctNoTemplateValue(t, e.parent, rec.Body.String())
		})
	}
}
