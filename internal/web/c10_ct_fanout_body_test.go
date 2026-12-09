package web

import (
	"net/http"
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

// c10ctKidVars returns kid's profile dev (nil when it does not exist).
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

// c10ctRefused sends body to path and fails unless the answer is 400 with
// exactly the error text want and nothing was audited.
func c10ctRefused(t *testing.T, e *phaseCEnv, what, path string, body map[string]any, want string) {
	t.Helper()
	before := len(hdlAuditEntries(t, e.parent))
	rec := e.req(t, http.MethodPost, path, authFull, body)
	if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"`+want+`"}`+"\n" {
		t.Fatalf("%s: %d %s, want 400 %q", what, rec.Code, rec.Body.String(), want)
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
	if got := c10ctKidVars(t, e, "dev")["A"]; got != c10ctSeeded {
		t.Fatalf("a refused fan-out set changed kid's value to %q", got)
	}
	empty := map[string]any{"value": ""}
	for k, v := range base {
		empty[k] = v
	}
	if rec := e.req(t, http.MethodPost, "/api/v1/fanout/use", authFull, empty); rec.Code != http.StatusOK {
		t.Fatalf("an explicit empty value: %d %s", rec.Code, rec.Body.String())
	}
	if vars := c10ctKidVars(t, e, "dev"); vars == nil || vars["A"] != "" {
		t.Fatalf("an explicit empty value was not written: %v", vars)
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
		t.Fatalf("kid's profile dev changed: %v", vars)
	}
	if vars := c10ctKidVars(t, e, "base"); vars != nil {
		t.Fatalf("the template reached kid: %v", vars)
	}
	c10ctNoTemplateValue(t, e.parent)
}
