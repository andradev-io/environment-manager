package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// c10cwValue is a variable value the C10 cw tests send; it must never be
// found in an answer, a log or the audit log.
const c10cwValue = "c10-cw-value-never-logged"

// c10cwNoTrace fails when value is in the answer of rec, the web or hub log
// of e, or its audit log. It names where, never the text it was found in;
// call it before anything that prints the answer or an audit entry, so a
// value never reaches a failure message either.
func c10cwNoTrace(t *testing.T, e *writeEnv, rec *httptest.ResponseRecorder, value string) {
	t.Helper()
	for where, text := range map[string]string{
		"the answer":    rec.Body.String(),
		"the web log":   e.webLog.String(),
		"the hub log":   e.hubLog.String(),
		"the audit log": hdlAuditRaw(t, e.state.Dir()),
	} {
		if strings.Contains(text, value) {
			t.Fatalf("the value reached %s", where)
		}
	}
}

// c10cwKept fails unless the child's profile dev still holds exactly one
// variable, API_URL, with the value want. It never prints a value.
func c10cwKept(t *testing.T, e *writeEnv, want string) {
	t.Helper()
	p, err := e.store.Get("dev")
	if err != nil {
		t.Fatalf("child store: %v", err)
	}
	v, ok := p.Vars["API_URL"]
	if len(p.Vars) != 1 || !ok || v != want {
		names := make([]string, 0, len(p.Vars))
		for k := range p.Vars {
			names = append(names, k)
		}
		t.Fatalf("the child's profile changed: names %q, API_URL present %v, API_URL kept %v", names, ok, v == want)
	}
}

// C10 #1: a set whose body has no "value", or "value": null, answers 400
// "value is required"; a put whose vars hold a null answers 400 naming the
// first such variable in name order. Nothing is relayed (the child keeps its
// value) and nothing is audited, like the handlers' other input checks.
// Before the fix the set answered 200 and blanked the variable on the child,
// and the put stored "".
func TestC10cwWriteWithoutValueRefused(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	if err := e.store.SetVar("dev", "API_URL", c10cwValue); err != nil {
		t.Fatal(err)
	}
	const (
		set = "/api/v1/machines/kid/profiles/dev/set"
		put = "/api/v1/machines/kid/profiles/dev"
	)
	cases := []struct {
		what, method, path string
		body               any
		want               string
	}{
		{"a set without a value", http.MethodPost, set,
			map[string]any{"variable": "API_URL"}, "value is required"},
		{"a set with a null value", http.MethodPost, set,
			map[string]any{"variable": "API_URL", "value": nil}, "value is required"},
		{"a put with a null value", http.MethodPut, put,
			map[string]any{"vars": map[string]any{"API_URL": nil}}, `variable "API_URL" has no value`},
		{"a put whose first null is not its first name", http.MethodPut, put,
			map[string]any{"vars": map[string]any{"API_URL": c10cwValue, "M_VAR": nil, "Z_VAR": nil}}, `variable "M_VAR" has no value`},
	}
	for _, c := range cases {
		rec := e.writeReq(t, c.method, c.path, authFull, c.body)
		c10cwNoTrace(t, e, rec, c10cwValue)
		hdlWant(t, c.what, rec, http.StatusBadRequest)
		if got := hdlErrorText(t, rec); got != c.want {
			t.Fatalf("%s: error %q, want %q", c.what, got, c.want)
		}
		c10cwKept(t, e, c10cwValue)
	}
	if n := len(hdlAuditEntries(t, e.state.Dir())); n != 0 {
		t.Fatalf("the refused writes wrote %d audit lines", n)
	}

	// An empty string is a value like any other: it is relayed and stored.
	rec := e.writeReq(t, http.MethodPost, set, authFull, setVarRequest{Variable: "API_URL", Value: ""})
	hdlWant(t, "a set with an empty value", rec, http.StatusOK)
	c10cwKept(t, e, "")
}
