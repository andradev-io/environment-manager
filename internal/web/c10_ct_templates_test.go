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
				t.Fatalf("create: %s, want 500 internal error", c10ctAnswer(t, rec))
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

// c10ctStoreTemplates writes raw as templates.json, the way an envmgr from
// before a check stored it.
func c10ctStoreTemplates(t *testing.T, parent, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(parent, "templates.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

// c10ctTemplatesRaw returns templates.json as stored.
func c10ctTemplatesRaw(t *testing.T, parent string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parent, "templates.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// c10ctLastLines returns the audit lines written since before (a count of
// lines).
func c10ctLastLines(t *testing.T, parent string, before int) []auditEntry {
	t.Helper()
	return hdlAuditEntries(t, parent)[before:]
}

// #2: a template save refuses a variable a parent may not write
// (remote.CheckVarWrite: a name in the ENVMGR_ namespace, in any case, or a
// value with a NUL byte) before the store is read: 400 naming the
// variable, not audited, nothing stored. A value kept with null is checked
// as well, since the save would store it again: a template stored before
// the check existed cannot be saved with it, a refusal that depends on what
// is stored and is audited like the others.
func TestC10TemplateSaveRefusesReservedNamesAndNUL(t *testing.T) {
	e := newPhaseCEnv(t)
	cases := []struct {
		what, path string
		vars       map[string]any
		want       string
	}{
		{"a reserved name", "/api/v1/templates/res?create=1", map[string]any{"ENVMGR_HOME": c10ctTemplateValue, "OK": "v"},
			`variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{"a reserved name in lower case", "/api/v1/templates/res?create=1", map[string]any{"envmgr_pinned": c10ctTemplateValue},
			`variable "envmgr_pinned" uses the reserved ENVMGR_ prefix`},
		{"a reserved name kept with null", "/api/v1/templates/res", map[string]any{"ENVMGR_HOME": nil},
			`variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{"a NUL byte", "/api/v1/templates/nul?create=1", map[string]any{"A": c10ctTemplateValue + "\x00"},
			`value of "A" contains a NUL byte`},
	}
	for _, c := range cases {
		before := len(hdlAuditEntries(t, e.parent))
		rec := e.req(t, http.MethodPut, c.path, authFull, map[string]any{"vars": c.vars})
		if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != c.want {
			t.Fatalf("%s: %s, want 400 %q", c.what, c10ctAnswer(t, rec), c.want)
		}
		if added := c10ctLastLines(t, e.parent, before); len(added) != 0 {
			t.Fatalf("%s: refused input was audited: %+v", c.what, added)
		}
	}
	if m, err := templatesFor(e.parent).list(); err != nil || len(m) != 0 {
		t.Fatalf("refused saves stored %d templates (%v)", len(m), err)
	}

	stored := `{"old":{"vars":{"A":"` + c10ctTemplateValue + `\u0000","B":"` + c10ctTemplateValue + `"}}}`
	c10ctStoreTemplates(t, e.parent, stored)
	before := len(hdlAuditEntries(t, e.parent))
	rec := e.req(t, http.MethodPut, "/api/v1/templates/old", authFull,
		map[string]any{"vars": map[string]any{"A": nil, "B": "changed"}})
	const want = `value of "A" contains a NUL byte`
	if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != want {
		t.Fatalf("keeping a stored NUL value: %s, want 400 %q", c10ctAnswer(t, rec), want)
	}
	added := c10ctLastLines(t, e.parent, before)
	if len(added) != 1 || added[0].Op != "templates.put" || added[0].Target != "old" || added[0].Result != "error" || added[0].Error != want {
		t.Fatalf("audit lines %+v, want one templates.put error %q", added, want)
	}
	if c10ctTemplatesRaw(t, e.parent) != stored {
		t.Fatal("a refused save changed templates.json")
	}
	c10ctNoTemplateValue(t, e.parent, rec.Body.String())
}

// #2: a template push refuses, before any relay, a stored template holding
// a variable a parent may not write (stored before saves checked it): 400
// naming the variable, audited like the other push refusals that depend on
// what is stored (fanout.put, the template and the tags, no machine), and
// nothing reaches a machine. Before, every machine refused the put in the
// relay and the push answered 200 with a relay_error per machine.
func TestC10PushRefusesStoredReservedNamesAndNUL(t *testing.T) {
	e := c10ctFanoutEnv(t)
	c10ctStoreTemplates(t, e.parent, `{
		"res": {"vars": {"ENVMGR_HOME": "`+c10ctTemplateValue+`", "OK": "`+c10ctTemplateValue+`"}},
		"nul": {"vars": {"A": "`+c10ctTemplateValue+`\u0000"}}
	}`)
	cases := []struct{ template, want string }{
		{"res", `variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{"nul", `value of "A" contains a NUL byte`},
	}
	for _, c := range cases {
		before := len(hdlAuditEntries(t, e.parent))
		rec := e.req(t, http.MethodPost, "/api/v1/fanout/push-template", authFull,
			map[string]any{"tags": []string{"fleet"}, "template": c.template})
		if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != c.want {
			t.Fatalf("push %s: %s, want 400 %q", c.template, c10ctAnswer(t, rec), c.want)
		}
		added := c10ctLastLines(t, e.parent, before)
		if len(added) != 1 {
			t.Fatalf("push %s: %d audit lines, want 1: %+v", c.template, len(added), added)
		}
		if got := added[0]; got.Op != "fanout.put" || got.Profile != c.template || got.Machine != "" ||
			len(got.Tags) != 1 || got.Tags[0] != "fleet" || got.Result != "error" || got.Error != c.want {
			t.Fatalf("push %s: audit line %+v", c.template, got)
		}
		if c10ctKidVars(t, e, c.template) != nil {
			t.Fatalf("push %s reached kid", c.template)
		}
		c10ctNoTemplateValue(t, e.parent, rec.Body.String())
	}
}

// #29: pushing a template that holds no variables is refused with 400
// "template has no variables", audited like the other push refusals that
// depend on what is stored, because its one put per machine would replace
// the profile of that name with one that has no variables on every tagged
// machine. Saving an empty template stays allowed: the panel creates a
// template from its name alone, and an edit may remove every row.
func TestC10PushRefusesAnEmptyTemplate(t *testing.T) {
	e := c10ctFanoutEnv(t)
	for _, c := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v1/templates/dev?create=1", map[string]any{"vars": map[string]any{}}},
		{"/api/v1/templates/bare?create=1", map[string]any{}},
	} {
		if rec := e.req(t, http.MethodPut, c.path, authFull, c.body); rec.Code != http.StatusOK {
			t.Fatalf("saving an empty template %s: %s", c.path, c10ctAnswer(t, rec))
		}
	}
	const want = "template has no variables"
	for _, name := range []string{"dev", "bare"} {
		before := len(hdlAuditEntries(t, e.parent))
		rec := e.req(t, http.MethodPost, "/api/v1/fanout/push-template", authFull,
			map[string]any{"tags": []string{"fleet"}, "template": name})
		if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != want {
			t.Fatalf("push %s: %s, want 400 %q", name, c10ctAnswer(t, rec), want)
		}
		added := c10ctLastLines(t, e.parent, before)
		if len(added) != 1 {
			t.Fatalf("push %s: %d audit lines, want 1: %+v", name, len(added), added)
		}
		if got := added[0]; got.Op != "fanout.put" || got.Profile != name || got.Machine != "" ||
			len(got.Tags) != 1 || got.Tags[0] != "fleet" || got.Result != "error" || got.Error != want {
			t.Fatalf("push %s: audit line %+v", name, got)
		}
	}
	if vars := c10ctKidVars(t, e, "dev"); len(vars) != 1 || vars["A"] != c10ctSeeded {
		t.Fatalf("kid's profile dev changed (variables %v)", c10ctNames(vars))
	}
	if c10ctKidVars(t, e, "bare") != nil {
		t.Fatal("the empty template bare reached kid")
	}
}
