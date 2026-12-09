package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// C10 #2: a variable in envmgr's own ENVMGR_ namespace (any case), or a value
// with a NUL byte, is refused by the hub with remote.CheckVarWrite's text
// before anything is relayed: 400, not audited, like the handlers' other
// input checks (the child refuses it again in Job.Validate). Before the fix
// the hub relayed it, Hub.Relay's own validation refused it, and the caller
// got 500 "internal error" with a "relay failed" audit line.
func TestC10cwReservedNameAndNULValueRefused(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	if err := e.store.SetVar("dev", "API_URL", c10cwValue); err != nil {
		t.Fatal(err)
	}
	const (
		set = "/api/v1/machines/kid/profiles/dev/set"
		put = "/api/v1/machines/kid/profiles/dev"
	)
	sent := "c10-cw-other-value"
	withNUL := sent + "\x00tail"
	cases := []struct {
		what, method, path string
		body               any
		want               string
	}{
		{"a set of ENVMGR_HOME", http.MethodPost, set,
			setVarRequest{Variable: "ENVMGR_HOME", Value: sent}, `variable "ENVMGR_HOME" uses the reserved ENVMGR_ prefix`},
		{"a set of a lower-case reserved name", http.MethodPost, set,
			setVarRequest{Variable: "envmgr_pinned", Value: sent}, `variable "envmgr_pinned" uses the reserved ENVMGR_ prefix`},
		{"a set of a value with a NUL byte", http.MethodPost, set,
			setVarRequest{Variable: "API_URL", Value: withNUL}, `value of "API_URL" contains a NUL byte`},
		{"a put with a reserved name", http.MethodPut, put,
			putProfileRequest{Vars: map[string]string{"API_URL": sent, "ENVMGR_X": sent}}, `variable "ENVMGR_X" uses the reserved ENVMGR_ prefix`},
		{"a put with a NUL byte in a value", http.MethodPut, put,
			putProfileRequest{Vars: map[string]string{"API_URL": sent, "B_VAR": withNUL}}, `value of "B_VAR" contains a NUL byte`},
	}
	for _, c := range cases {
		rec := e.writeReq(t, c.method, c.path, authFull, c.body)
		c10cwNoTrace(t, e, rec, sent)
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
	if strings.Contains(e.webLog.String(), "relay:") {
		t.Fatal("a refused write reached the relay")
	}

	// Unset keeps working for such a name, so one stored before the hub
	// refused them can still be removed from the panel.
	if err := e.store.SetVar("dev", "ENVMGR_OLD", sent); err != nil {
		t.Fatal(err)
	}
	rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/unset", authFull, unsetVarRequest{Variable: "ENVMGR_OLD"})
	hdlWant(t, "an unset of a reserved name", rec, http.StatusOK)
	c10cwKept(t, e, c10cwValue)
}
