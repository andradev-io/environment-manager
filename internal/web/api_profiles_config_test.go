package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// Phase G (test groups 6 and 7): the config blocks in the panel's read
// routes, the locked-profile redaction and the reveal order.

func cfgBlock(names ...string) *remote.InventoryConfig {
	return &remote.InventoryConfig{Type: "config-server", Server: "https://config.example.com", App: "billing", Env: "dev",
		SetBy: "local", KeyState: "stored", KeyScope: "app", RemoteCount: len(names) + 3, RemoteNamesCut: true, RemoteNames: names}
}

func (e *srcEnv) seedConfigInventory(t *testing.T) {
	t.Helper()
	e.saveInventory(t,
		remote.InventoryProfile{Name: "open", VarNames: []string{"LOCAL_A", "SHARED"}, Config: cfgBlock("REMOTE_A", "SHARED")},
		remote.InventoryProfile{Name: "locked", VarNames: []string{"SECRET_REF"}, HasReferences: true, Config: cfgBlock("REMOTE_L")},
		remote.InventoryProfile{Name: "broken", VarNames: []string{}, ConfigInvalid: true},
		remote.InventoryProfile{Name: "plain", VarNames: []string{"X"}},
	)
}

func (e *srcEnv) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := e.do(t, http.MethodGet, path, e.sess, "", nil, nil)
	hdlWant(t, path, rec, http.StatusOK)
	return rec
}

// rawProfiles decodes the profiles of a body as raw key maps.
func rawProfiles(t *testing.T, b []byte, path ...string) []map[string]json.RawMessage {
	t.Helper()
	var cur json.RawMessage = b
	for _, k := range path {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(cur, &m); err != nil {
			t.Fatalf("decode %s: %v", k, err)
		}
		cur = m[k]
	}
	var out []map[string]json.RawMessage
	if err := json.Unmarshal(cur, &out); err != nil {
		t.Fatalf("decode profiles: %v", err)
	}
	return out
}

func checkConfigProfiles(t *testing.T, where string, profiles []map[string]json.RawMessage) {
	t.Helper()
	seen := 0
	for _, p := range profiles {
		var name string
		_ = json.Unmarshal(p["name"], &name)
		if checkConfigProfile(t, where, name, p) {
			seen++
		}
	}
	if seen != 4 {
		t.Fatalf("%s: saw %d of 4 profiles", where, seen)
	}
}

// checkConfigProfile checks the config keys of the seeded profile name in
// p, and reports whether name is one of the seeded profiles.
func checkConfigProfile(t *testing.T, where, name string, p map[string]json.RawMessage) bool {
	t.Helper()
	var c *remote.InventoryConfig
	if raw, ok := p["config"]; ok {
		c = &remote.InventoryConfig{}
		if err := json.Unmarshal(raw, c); err != nil {
			t.Fatal(err)
		}
	}
	_, invalid := p["configInvalid"]
	switch name {
	case "open":
		if c == nil || !slices.Equal(c.RemoteNames, []string{"REMOTE_A", "SHARED"}) || c.RemoteCount != 5 || invalid {
			t.Fatalf("%s open: %+v", where, c)
		}
	case "locked":
		if c == nil || c.RemoteNames == nil || len(c.RemoteNames) != 0 || c.RemoteCount != 4 || c.App != "billing" {
			t.Fatalf("%s locked: %+v", where, c)
		}
		if !strings.Contains(string(p["config"]), `"remoteNames":[]`) {
			t.Fatalf("%s locked: remoteNames not an empty list: %s", where, p["config"])
		}
	case "broken":
		if c != nil || string(p["configInvalid"]) != "true" {
			t.Fatalf("%s broken: config %v invalid %s", where, c, p["configInvalid"])
		}
	case "plain":
		if c != nil || invalid {
			t.Fatalf("%s plain carries config keys", where)
		}
	default:
		return false
	}
	return true
}

func TestConfigBlocksInReadRoutes(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	e.seedConfigInventory(t)
	checkConfigProfiles(t, "GET /api/v1/profiles", rawProfiles(t, e.get(t, "/api/v1/profiles").Body.Bytes(), "profiles"))
	checkConfigProfiles(t, "GET /api/v1/machines/kid", rawProfiles(t, e.get(t, "/api/v1/machines/kid").Body.Bytes(), "inventory", "profiles"))
	checkConfigProfiles(t, "GET /api/v1/machines/kid/inventory", rawProfiles(t, e.get(t, "/api/v1/machines/kid/inventory").Body.Bytes(), "profiles"))
	for _, name := range []string{"open", "locked", "broken", "plain"} {
		var detail struct {
			Instances []map[string]json.RawMessage `json:"instances"`
		}
		if err := json.Unmarshal(e.get(t, "/api/v1/profiles/"+name).Body.Bytes(), &detail); err != nil || len(detail.Instances) != 1 {
			t.Fatalf("detail %s: %v", name, err)
		}
		checkConfigProfile(t, "GET /api/v1/profiles/"+name, name, detail.Instances[0])
	}
	// The redaction never changes the stored inventory.
	all, err := e.state.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all["kid"].Profiles {
		if p.Name == "locked" && !slices.Equal(p.Config.RemoteNames, []string{"REMOTE_L"}) {
			t.Fatal("the redaction changed the stored inventory")
		}
	}
	// The loopback admin route serves the stored inventory unredacted (the
	// recorded exception: only the hub's owner reads it).
	r := httptest.NewRequest(http.MethodGet, "/admin/v1/inventory/kid", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("Authorization", "Bearer adm")
	rec := httptest.NewRecorder()
	e.hub.AdminHandler("adm").ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "REMOTE_L") {
		t.Fatalf("admin inventory: %d %s", rec.Code, rec.Body)
	}
}

func (e *srcEnv) reveal(t *testing.T, prof, variable, code string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodPost, "/api/v1/profiles/"+prof+"/reveal", e.newSession(t), "", map[string]any{"machine": "kid", "variable": variable, "totpCode": code}, nil)
}

// Reveal order: a remote-only name and an unreadable inventory are refused
// before the TOTP step, audited, and leave the code unused; a name that is
// also a local override is revealed (its local value); the later refusals
// keep today's texts. A locked profile's remote-only name is not refused
// before the step: it gets the references refusal after it (G3-14).
func TestRevealOrderWithConfigNames(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	if err := e.store.SetVar("open", "SHARED", "local-shared-value"); err != nil {
		t.Fatal(err)
	}
	e.seedConfigInventory(t)
	code := e.code(t)
	rec := e.reveal(t, "open", "REMOTE_A", code)
	wantCodeErr(t, "remote only", rec, http.StatusBadRequest, "remote_variable", remoteVariableText)
	if last := hdlLastEntry(t, e.dir); last.Op != "profiles.reveal" || last.Result != "error" || last.Error != remoteVariableText || last.Variable != "REMOTE_A" {
		t.Fatalf("remote_variable audit %+v", last)
	}
	inv := filepath.Join(e.dir, "inventory.json")
	saved, err := os.ReadFile(inv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inv, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	hdlWant(t, "inventory unreadable", e.reveal(t, "open", "SHARED", code), http.StatusInternalServerError)
	if last := hdlLastEntry(t, e.dir); last.Result != "error" || last.Error != "internal error" {
		t.Fatalf("inventory failure audit %+v", last)
	}
	if err := os.WriteFile(inv, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := len(e.kid.received()); n != 0 {
		t.Fatalf("relayed %d jobs before the TOTP step", n)
	}
	// The code is still unused: the override is revealed with it.
	rec = e.reveal(t, "open", "SHARED", code)
	hdlWant(t, "override", rec, http.StatusOK)
	if v := dfDecode[revealResponse](t, rec); v.Value != "local-shared-value" {
		t.Fatalf("override value %q", v.Value)
	}
	// After the step: references keep their text, also for a remote-only
	// name of a locked profile; a missing profile its.
	for _, v := range []string{"SECRET_REF", "REMOTE_L"} {
		rec = e.reveal(t, "locked", v, e.code(t))
		hdlWant(t, "references "+v, rec, http.StatusBadRequest)
		if hdlErrorText(t, rec) != "profile has secret references; values cannot be revealed" {
			t.Fatalf("references text for %s: %q", v, hdlErrorText(t, rec))
		}
	}
	hdlWant(t, "unknown profile", e.reveal(t, "ghost", "X", e.code(t)), http.StatusNotFound)
	// Those two spent their codes: reusing one fails.
	c2 := e.code(t)
	hdlWant(t, "unknown profile again", e.reveal(t, "ghost", "X", c2), http.StatusNotFound)
	hdlWant(t, "spent code", e.reveal(t, "open", "SHARED", c2), http.StatusUnauthorized)
}

// A locked profile (secret references) hides its names on every panel route
// (G3-14), so the reveal must not tell its remote-only names from unknown
// ones: with a wrong TOTP code both get the same 401, with a right one the
// same references refusal; no remote_variable answer or audit line, nothing
// relayed. (Before the fix the remote-only name got 400 remote_variable
// before the TOTP step, whatever the code.)
func TestRevealLockedRemoteNameHidden(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	e.seedConfigInventory(t)
	good := e.code(t)
	wrong := []byte(good)
	for i := range wrong {
		wrong[i] = '0' + (wrong[i]-'0'+5)%10
	}
	type answer struct {
		status int
		body   string
	}
	try := func(variable, code string) answer {
		rec := e.reveal(t, "locked", variable, code)
		return answer{rec.Code, rec.Body.String()}
	}
	remoteWrong, unknownWrong := try("REMOTE_L", string(wrong)), try("NOT_THERE", string(wrong))
	if remoteWrong.status != http.StatusUnauthorized || remoteWrong != unknownWrong {
		t.Fatalf("wrong code: remote-only name %+v, unknown name %+v", remoteWrong, unknownWrong)
	}
	refused := answer{http.StatusBadRequest, ""}
	for _, v := range []string{"REMOTE_L", "NOT_THERE"} {
		got := try(v, e.code(t))
		if got.status != refused.status || !strings.Contains(got.body, "profile has secret references; values cannot be revealed") || strings.Contains(got.body, "remote_variable") {
			t.Fatalf("right code, %s: %+v", v, got)
		}
		if refused.body == "" {
			refused.body = got.body
		} else if got.body != refused.body {
			t.Fatalf("right code: %s answered %q, the other name %q", v, got.body, refused.body)
		}
	}
	for _, a := range hdlAuditEntries(t, e.dir) {
		if a.Error == remoteVariableText {
			t.Fatalf("a locked profile's name was refused as remote: %+v", a)
		}
	}
	if n := len(e.kid.received()); n != 0 {
		t.Fatalf("relayed %d jobs for a locked profile", n)
	}
}
