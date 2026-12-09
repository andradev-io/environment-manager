package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// TestC10clHostsRefusalsBeforeTheCode (C10 #16): a real hosts apply that the
// hub refuses from its cached inventory (a profile marked as holding secret
// references, 400) or because the machine is offline (409), and a real
// unapply on an offline machine, are refused before the TOTP code is
// verified. The refusals are answered and audited as before, and the same
// code then applies a profile in the same session (same step). A dry run
// and the real write answer the same refusal for the same machine state.
func TestC10clHostsRefusalsBeforeTheCode(t *testing.T) {
	e := newC10csEnv(t)
	if err := e.store.SetHost("dev", "10.0.0.1", "app.local"); err != nil {
		t.Fatal(err)
	}
	refs := remote.InventoryResult{Profiles: []remote.InventoryProfile{{Name: "refs", HasReferences: true}}}
	for _, m := range []string{"kid", "sleepy", "ro", "plain"} {
		if err := e.state.SaveInventory(m, refs); err != nil {
			t.Fatal(err)
		}
	}
	code := e.code(t)
	m := "/api/v1/machines/"
	const refsAnswer = "profile has secret references; the panel cannot change it (manage it on the machine)"
	before := e.hostsText(t)

	cases := []struct {
		what, path, op, machine string
		status                  int
		answer, audit           string
	}{
		{"apply of a reference profile", m + "kid/profiles/refs/apply", "hosts.apply-profile", "kid", http.StatusBadRequest, refsAnswer, "profile has secret references"},
		{"apply on an offline machine", m + "sleepy/profiles/dev/apply", "hosts.apply-profile", "sleepy", http.StatusConflict, "agent is offline", "offline"},
		{"apply of a reference profile on an offline machine", m + "sleepy/profiles/refs/apply", "hosts.apply-profile", "sleepy", http.StatusConflict, "agent is offline", "offline"},
		{"unapply on an offline machine", m + "sleepy/hosts/apply", "hosts.unapply", "sleepy", http.StatusConflict, "agent is offline", "offline"},
		{"apply of a reference profile on a read-only machine", m + "ro/profiles/refs/apply", "hosts.apply-profile", "ro", http.StatusForbidden, remote.ErrAgentReadOnly.Error(), "agent is read-only"},
		{"apply of a reference profile without the hosts grant", m + "plain/profiles/refs/apply", "hosts.apply-profile", "plain", http.StatusForbidden, remote.ErrAgentNoHosts.Error(), "hosts editing was not granted"},
		{"apply of a reference profile on an unknown machine", m + "ghost/profiles/refs/apply", "hosts.apply-profile", "ghost", http.StatusNotFound, "machine not found", "machine not found"},
	}
	for _, c := range cases {
		// The dry run: the same answer, not audited.
		audited := e.auditCount(t)
		c10csWant(t, c.what+" (dry run)", hdlDo(t, e.handler, http.MethodPost, c.path, e.sess, "",
			map[string]any{"dryRun": true}), c.status, c.answer)
		e.c10csNoAuditSince(t, c.what+" (dry run)", audited)
		// The real write, with the code: the same answer, audited.
		c10csWant(t, c.what, hdlDo(t, e.handler, http.MethodPost, c.path, e.sess, "",
			map[string]any{"totpCode": code}), c.status, c.answer)
		last := hdlLastEntry(t, e.parent)
		if last.Op != c.op || last.Machine != c.machine || last.Result != "error" || last.Error != c.audit || last.Who != "admin" {
			t.Fatalf("%s: audit entry %+v", c.what, last)
		}
	}
	if got := e.hostsText(t); got != before {
		t.Fatalf("a refused request reached the child:\n%s", got)
	}

	// None of the refusals spent the code.
	hdlWant(t, "apply with the code the refusals carried", hdlDo(t, e.handler, http.MethodPost, m+"kid/profiles/dev/apply", e.sess, "",
		map[string]any{"totpCode": code}), http.StatusOK)
	if !strings.Contains(e.hostsText(t), "10.0.0.1 app.local") {
		t.Fatalf("apply did not reach the child:\n%s", e.hostsText(t))
	}
	c10csWant(t, "the same code again", hdlDo(t, e.handler, http.MethodPost, m+"kid/hosts/apply", e.sess, "",
		map[string]any{"totpCode": code}), http.StatusUnauthorized, "invalid TOTP code")
	for _, log := range []string{e.webLog.String(), e.hubLog.String()} {
		if strings.Contains(log, code) {
			t.Fatal("a TOTP code reached a log")
		}
	}
}
