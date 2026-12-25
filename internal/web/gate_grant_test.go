package web

import (
	"net/http"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Phase F gate: a draft whose token was revoked before the packages grant
// was removed is closed by the lazy rule (token_revoked), not by the
// removal: it is not counted in cancelledDrafts and gets no packages.cancel
// audit entry.
func TestGateGrantRemovalLeavesRevokedTokenDraft(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	d := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	if err := admin.RevokeToken(e.dir, "ci"); err != nil {
		t.Fatal(err)
	}
	before := len(e.audit(t))
	got := e.removePackages(t, "kid")
	if got.CancelledDrafts == nil || *got.CancelledDrafts != 0 {
		t.Fatalf("removal answer %+v", got)
	}
	entries := e.auditSince(t, before)
	if len(entries) != 1 || entries[0].Op != "grants.remove" {
		t.Fatalf("audit entries %+v", entries)
	}
	r := f5Request(t, "get draft", e.do(t, http.MethodGet, pkgPath("kid", "requests", d.ID), e.sess, "", nil, nil), http.StatusOK)
	if r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonTokenRevoked {
		t.Fatalf("draft after the removal %+v", r)
	}
}
