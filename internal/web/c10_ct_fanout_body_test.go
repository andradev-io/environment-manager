package web

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// C10 fix round, package ct: the request bodies of the fan-out routes.

// fanoutRequest is the body the fan-out tests send to any fan-out route: the
// union of the four routes' fields. Each route now decodes only its own
// fields, so every field but the tags is left out when empty; a body then
// carries only the fields a test sets, and the route it is meant for
// accepts it.
type fanoutRequest struct {
	Tags     []string `json:"tags"`
	Profile  string   `json:"profile,omitempty"`
	Variable string   `json:"variable,omitempty"`
	Value    string   `json:"value,omitempty"`
	Template string   `json:"template,omitempty"`
}

// c10ctFanoutEnv is a phase C env with the online machine kid tagged
// "fleet", whose store holds profile dev {A: c10ctSeeded}.
func c10ctFanoutEnv(t *testing.T) *phaseCEnv {
	t.Helper()
	e := newPhaseCEnv(t, "kid")
	if err := e.state.SetTags("kid", []string{"fleet"}); err != nil {
		t.Fatal(err)
	}
	if err := e.stores["kid"].SetVar("dev", "A", c10ctSeeded); err != nil {
		t.Fatal(err)
	}
	return e
}

// c10ctSeeded is the value kid's profile dev starts with.
const c10ctSeeded = "c10ct-seeded-value"

// c10ctKidVars returns the variables of kid's profile name (nil when the
// profile does not exist). Failure messages name variables, never values.
func c10ctKidVars(t *testing.T, e *phaseCEnv, name string) map[string]string {
	t.Helper()
	p, err := e.stores["kid"].Get(name)
	if err == profile.ErrNotFound {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if p.Vars == nil {
		return map[string]string{}
	}
	return p.Vars
}

// c10ctNames returns the variable names of vars, sorted, for a failure
// message that must not show the values.
func c10ctNames(vars map[string]string) []string {
	return slices.Sorted(maps.Keys(vars))
}

// c10ctAnswer describes an answer for a failure message: its status and its
// error text (a fan-out or template answer never holds a value).
func c10ctAnswer(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	return fmt.Sprintf("%d %q", rec.Code, hdlErrorText(t, rec))
}

// c10ctRefused sends body to path and fails unless the answer is 400 with
// exactly the error text want and nothing was audited.
func c10ctRefused(t *testing.T, e *phaseCEnv, what, path string, body map[string]any, want string) {
	t.Helper()
	before := len(hdlAuditEntries(t, e.parent))
	rec := e.req(t, http.MethodPost, path, authFull, body)
	if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != want || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%s: %s, want 400 %q", what, c10ctAnswer(t, rec), want)
	}
	if added := hdlAuditEntries(t, e.parent)[before:]; len(added) != 0 {
		t.Fatalf("%s: a refused request was audited: %+v", what, added)
	}
}

// #27: a fan-out set whose value is missing or null is refused before any
// relay, instead of writing an empty value on every tagged machine. An
// explicit empty string is still a value.
func TestC10FanoutUseNeedsAValue(t *testing.T) {
	e := c10ctFanoutEnv(t)
	base := map[string]any{"tags": []string{"fleet"}, "profile": "dev", "variable": "A"}
	c10ctRefused(t, e, "no value", "/api/v1/fanout/use", base, "value is required")
	withNull := map[string]any{"value": nil}
	for k, v := range base {
		withNull[k] = v
	}
	c10ctRefused(t, e, "a null value", "/api/v1/fanout/use", withNull, "value is required")
	if c10ctKidVars(t, e, "dev")["A"] != c10ctSeeded {
		t.Fatal("a refused fan-out set changed kid's variable A")
	}
	empty := map[string]any{"value": ""}
	for k, v := range base {
		empty[k] = v
	}
	if rec := e.req(t, http.MethodPost, "/api/v1/fanout/use", authFull, empty); rec.Code != http.StatusOK {
		t.Fatalf("an explicit empty value: %s", c10ctAnswer(t, rec))
	}
	if vars := c10ctKidVars(t, e, "dev"); vars == nil || vars["A"] != "" {
		t.Fatal("an explicit empty value was not written to kid's variable A")
	}
}

// #2: a fan-out set refuses, before any relay, a variable a parent may not
// write (remote.CheckVarWrite): a name in envmgr's ENVMGR_ namespace, in
// any case, or a value with a NUL byte. The 400 names the variable, never
// the value, and is not audited. Before, every machine refused the job in
// the relay and the fan-out answered 200 with a relay_error per machine.
func TestC10FanoutUseRefusesReservedNamesAndNUL(t *testing.T) {
	e := c10ctFanoutEnv(t)
	cases := []struct{ variable, value, want string }{
		{"ENVMGR_HOME", "elsewhere", `variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{"envmgr_pinned", "dev", `variable "envmgr_pinned" uses the reserved ENVMGR_ prefix`},
		{"A", "a\x00b", `value of "A" contains a NUL byte`},
	}
	for _, c := range cases {
		c10ctRefused(t, e, c.variable, "/api/v1/fanout/use",
			map[string]any{"tags": []string{"fleet"}, "profile": "dev", "variable": c.variable, "value": c.value}, c.want)
	}
	if vars := c10ctKidVars(t, e, "dev"); len(vars) != 1 || vars["A"] != c10ctSeeded {
		t.Fatalf("kid's profile dev changed (variables %v)", c10ctNames(vars))
	}
}

// #28: each fan-out route decodes its own body, so a field of another
// fan-out op is an unknown field (400 invalid request body) and nothing is
// relayed or audited. Before, a body meant for unset sent to delete removed
// the whole profile on every tagged machine.
func TestC10FanoutRoutesRefuseOtherOpsFields(t *testing.T) {
	e := c10ctFanoutEnv(t)
	value := c10ctTemplateValue
	if err := templatesFor(e.parent).hdlPut("base", map[string]*string{"B": &value}, true); err != nil {
		t.Fatal(err)
	}
	tags := []string{"fleet"}
	cases := []struct {
		path string
		body map[string]any
	}{
		{"/api/v1/fanout/delete", map[string]any{"tags": tags, "profile": "dev", "variable": "A"}},
		{"/api/v1/fanout/delete", map[string]any{"tags": tags, "profile": "dev", "value": "x"}},
		{"/api/v1/fanout/delete", map[string]any{"tags": tags, "profile": "dev", "template": "base"}},
		{"/api/v1/fanout/unset", map[string]any{"tags": tags, "profile": "dev", "variable": "A", "value": "x"}},
		{"/api/v1/fanout/unset", map[string]any{"tags": tags, "profile": "dev", "variable": "A", "template": "base"}},
		{"/api/v1/fanout/use", map[string]any{"tags": tags, "profile": "dev", "variable": "A", "value": "x", "template": "base"}},
		{"/api/v1/fanout/push-template", map[string]any{"tags": tags, "template": "base", "profile": "dev"}},
		{"/api/v1/fanout/push-template", map[string]any{"tags": tags, "template": "base", "variable": "A"}},
		{"/api/v1/fanout/push-template", map[string]any{"tags": tags, "template": "base", "value": "x"}},
	}
	for _, c := range cases {
		c10ctRefused(t, e, c.path+" with another op's field", c.path, c.body, "invalid request body")
	}
	if vars := c10ctKidVars(t, e, "dev"); vars["A"] != c10ctSeeded || len(vars) != 1 {
		t.Fatalf("kid's profile dev changed (variables %v)", c10ctNames(vars))
	}
	if c10ctKidVars(t, e, "base") != nil {
		t.Fatal("the template reached kid")
	}
	c10ctNoTemplateValue(t, e.parent)
}
