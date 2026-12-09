package web

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// c10csWrongCode returns a six-digit code that VerifyCode refuses now and
// that is not the current code.
func c10csWrongCode(t *testing.T, secret string) string {
	t.Helper()
	current, _ := totpCode(t, secret)
	for i := 0; i < 1000000; i++ {
		c := fmt.Sprintf("%06d", i)
		if _, err := admin.VerifyCode(secret, c); err != nil && c != current {
			return c
		}
	}
	t.Fatal("no wrong code found")
	return ""
}

// C10 #16: a hosts apply or unapply, or a grant removal, that the hub
// refuses from the machine's record alone (unknown machine, no hosts grant,
// read-only machine, grant not held) is refused before the TOTP code is
// verified, so the code is not spent: the same code then works for an
// allowed request in the same session. The refusals are answered and
// audited as before; a missing code is a 400 and a wrong one a 401, neither
// audited.
func TestC10csHostsRefusalsKeepTheTOTPCode(t *testing.T) {
	e := newC10csEnv(t)
	if err := e.store.SetHost("dev", "10.0.0.1", "app.local"); err != nil {
		t.Fatal(err)
	}
	code := e.code(t)
	body := map[string]any{"totpCode": code}
	m := "/api/v1/machines/"
	audited := e.auditCount(t)
	cases := []struct {
		what, method, path string
		status             int
		answer, op, audit  string
		machine            string
	}{
		{"apply on an unknown machine", http.MethodPost, m + "ghost/profiles/dev/apply", http.StatusNotFound, "machine not found", "hosts.apply-profile", "machine not found", "ghost"},
		{"apply without the hosts grant", http.MethodPost, m + "plain/profiles/dev/apply", http.StatusForbidden, remote.ErrAgentNoHosts.Error(), "hosts.apply-profile", "hosts editing was not granted", "plain"},
		{"apply on a read-only machine", http.MethodPost, m + "ro/profiles/dev/apply", http.StatusForbidden, remote.ErrAgentReadOnly.Error(), "hosts.apply-profile", "agent is read-only", "ro"},
		{"unapply on an unknown machine", http.MethodPost, m + "ghost/hosts/apply", http.StatusNotFound, "machine not found", "hosts.unapply", "machine not found", "ghost"},
		{"unapply without the hosts grant", http.MethodPost, m + "plain/hosts/apply", http.StatusForbidden, remote.ErrAgentNoHosts.Error(), "hosts.unapply", "hosts editing was not granted", "plain"},
		{"unapply on a read-only machine", http.MethodPost, m + "ro/hosts/apply", http.StatusForbidden, remote.ErrAgentReadOnly.Error(), "hosts.unapply", "agent is read-only", "ro"},
		{"remove a grant of an unknown machine", http.MethodDelete, m + "ghost/grants/hosts", http.StatusNotFound, "machine not found", "grants.remove", "machine not found", "ghost"},
		{"remove a grant the machine does not hold", http.MethodDelete, m + "plain/grants/hosts", http.StatusNotFound, "the machine does not hold this grant", "grants.remove", "grant not held", "plain"},
	}
	for _, c := range cases {
		rec := hdlDo(t, e.handler, c.method, c.path, e.sess, "", body)
		c10csWant(t, c.what, rec, c.status, c.answer)
		last := hdlLastEntry(t, e.parent)
		if last.Op != c.op || last.Machine != c.machine || last.Result != "error" || last.Error != c.audit || last.Who != "admin" {
			t.Fatalf("%s: audit entry %+v", c.what, last)
		}
	}
	if n := e.auditCount(t) - audited; n != len(cases) {
		t.Fatalf("%d refusals wrote %d audit lines", len(cases), n)
	}
	audited = e.auditCount(t)

	// A missing code is refused before the machine is looked at; a wrong one
	// after it; neither is audited, and nothing reaches the child.
	before := e.hostsText(t)
	c10csWant(t, "apply on an unknown machine without a code", hdlDo(t, e.handler, http.MethodPost, m+"ghost/profiles/dev/apply", e.sess, "",
		map[string]any{}), http.StatusBadRequest, "totpCode is required")
	c10csWant(t, "remove a grant of an unknown machine without a code", hdlDo(t, e.handler, http.MethodDelete, m+"ghost/grants/hosts", e.sess, "",
		map[string]any{}), http.StatusBadRequest, "totpCode is required")
	c10csWant(t, "apply with a wrong code", hdlDo(t, e.handler, http.MethodPost, m+"kid/profiles/dev/apply", e.sess, "",
		map[string]any{"totpCode": c10csWrongCode(t, e.secret)}), http.StatusUnauthorized, "invalid TOTP code")
	e.c10csNoAuditSince(t, "missing and wrong codes", audited)
	if got := e.hostsText(t); got != before {
		t.Fatalf("a refused apply reached the child:\n%s", got)
	}

	// None of the refusals spent the code: it applies dev on kid now, in the
	// same session, and only then is it used up.
	hdlWant(t, "apply with the code the refusals carried", hdlDo(t, e.handler, http.MethodPost, m+"kid/profiles/dev/apply", e.sess, "", body), http.StatusOK)
	if !strings.Contains(e.hostsText(t), "10.0.0.1 app.local") {
		t.Fatalf("apply did not reach the child:\n%s", e.hostsText(t))
	}
	if last := hdlLastEntry(t, e.parent); last.Op != "hosts.apply-profile" || last.Machine != "kid" || last.Result != "ok" {
		t.Fatalf("apply entry %+v", last)
	}
	c10csWant(t, "the same code again", hdlDo(t, e.handler, http.MethodPost, m+"kid/hosts/apply", e.sess, "", body),
		http.StatusUnauthorized, "invalid TOTP code")
}

// C10 #16, grant removal: the refusals RemoveAgentCap would answer from the
// record alone leave the code unspent, so the same code then removes a grant
// the machine does hold (read-only machines included: nothing is relayed).
func TestC10csGrantRefusalsKeepTheTOTPCode(t *testing.T) {
	e := newC10csEnv(t)
	code := e.code(t)
	body := map[string]any{"totpCode": code}
	m := "/api/v1/machines/"
	for _, c := range []struct{ what, path, answer string }{
		{"unknown machine", m + "ghost/grants/hosts", "machine not found"},
		{"no grant at all", m + "plain/grants/inventory", "the machine does not hold this grant"},
		{"another grant held", m + "ro/grants/inventory", "the machine does not hold this grant"},
	} {
		c10csWant(t, c.what, hdlDo(t, e.handler, http.MethodDelete, c.path, e.sess, "", body), http.StatusNotFound, c.answer)
	}
	hdlWant(t, "remove ro's hosts grant with the same code", hdlDo(t, e.handler, http.MethodDelete, m+"ro/grants/hosts", e.sess, "", body), http.StatusOK)
	rec, err := e.state.Agent("ro")
	if err != nil {
		t.Fatal(err)
	}
	if remote.HasCap(rec.Caps, remote.CapHosts) {
		t.Fatalf("ro still holds the hosts grant: %v", rec.Caps)
	}
	if last := hdlLastEntry(t, e.parent); last.Op != "grants.remove" || last.Machine != "ro" || last.Target != remote.CapHosts || last.Result != "ok" {
		t.Fatalf("removal entry %+v", last)
	}
	c10csWant(t, "the same code again", hdlDo(t, e.handler, http.MethodDelete, m+"kid/grants/hosts", e.sess, "", body),
		http.StatusUnauthorized, "invalid TOTP code")
}

// The grant removal handler refuses an API token before anything else, so a
// token never reaches the audited refusals that now come before the TOTP
// re-check (the route table keeps tokens away already; this is the
// handler's own guard). The handler has no hub here: reaching it would
// panic.
func TestC10csGrantRemovalRefusesTokensFirst(t *testing.T) {
	h := &apiHandlers{log: log.New(io.Discard, "", 0)}
	for _, path := range []string{"/api/v1/machines/ghost/grants/hosts", "/api/v1/machines/bad%20name/grants/nope"} {
		r := httptest.NewRequest(http.MethodDelete, path, strings.NewReader(`{"totpCode":"123456"}`))
		r.SetPathValue("machine", strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/machines/"), "/")[0])
		r.SetPathValue("cap", r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		r = setTokenContext(r, admin.TokenRecord{Name: "bot", Scopes: []string{"hosts:write"}})
		rec := httptest.NewRecorder()
		h.removeGrant(rec, r)
		c10csWant(t, "token "+path, rec, http.StatusForbidden, hdlNotForTokens)
	}
}
