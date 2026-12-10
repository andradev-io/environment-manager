package web

import (
	"net/http"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// Section 6: an API token's create of a package request may not carry a
// totpCode key at all. An empty string or null is refused with the same 400
// and fixed text as a code, nothing is drafted or audited, and the draft
// without the key still goes through.
func TestFinTokenCreateRefusesAnyTOTPKey(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	for _, c := range []struct {
		name string
		code any
	}{
		{"an empty code", ""},
		{"a null code", nil},
		{"a code", "123456"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}, "totpCode": c.code})
			if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != packagesTokenTOTP {
				t.Fatalf("token create with %s: %d %s", c.name, rec.Code, rec.Body.String())
			}
		})
	}
	if a := e.audit(t); len(a) != 0 {
		t.Fatalf("a refused token create was audited: %+v", a)
	}
	list, err := e.hub.PackagesRequests("kid", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("a refused token create drafted %d requests", len(list))
	}
	if rec := e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}); rec.Code != http.StatusAccepted {
		t.Fatalf("token create without a code: %d %s", rec.Code, rec.Body.String())
	}
	// A code that is not a string or null is an invalid body, as before.
	rec := e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}, "totpCode": 123456})
	if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != "invalid request body" {
		t.Fatalf("token create with a number code: %d %s", rec.Code, rec.Body.String())
	}
}
