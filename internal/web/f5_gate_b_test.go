package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Phase F gate fixes of the web API: the not_delivered text of a cancel,
// the request id in a failed send's audit target, and a send's 202 when the
// mirror cannot be read back.

// A cancel no poll takes in time withdraws only the cancel: the request
// stays open at the machine and can still be approved there, so its
// not_delivered text must not say that nothing was stored. A request's (and
// a send's) text stays the one for a deleted record.
func TestF5NotDeliveredCancelSaysTheRequestIsUnchanged(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	h := e.stack.h
	req := h.packagesRelayErr("kid", remote.Job{Op: remote.OpPackagesRequest}, remote.ErrNotDelivered)
	if req.status != http.StatusGatewayTimeout || req.code != packagesCodeNotDelivered || req.msg != "the machine did not take the request in time; nothing was stored there" {
		t.Fatalf("request not delivered %+v", req)
	}
	cancel := h.packagesRelayErr("kid", remote.Job{Op: remote.OpPackagesCancel}, remote.ErrNotDelivered)
	if cancel.status != http.StatusGatewayTimeout || cancel.code != packagesCodeNotDelivered {
		t.Fatalf("cancel not delivered %+v", cancel)
	}
	if strings.Contains(cancel.msg, "nothing was stored") || !strings.Contains(cancel.msg, "the request is unchanged there") {
		t.Fatalf("cancel not delivered text %q", cancel.msg)
	}
	if cancel.auditText() != relayAuditMessage(remote.ErrNotDelivered) {
		t.Fatalf("cancel not delivered audit %q", cancel.auditText())
	}
}

// A draft's send the machine refuses after the TOTP step deletes the
// record, and the refusal carries no id: the packages.send audit entry
// still starts with the draft's request=<id> (section 8's target rule).
func TestF5FailedSendAuditKeepsTheRequestID(t *testing.T) {
	for _, code := range []string{remote.CodeUnknownGroup, remote.CodePlannerBusy} {
		t.Run(code, func(t *testing.T) {
			e := newPkgEnv(t, remote.RoleReadWrite, true)
			tok := hdlNewToken(t, e.dir, "ci", "packages:request")
			d := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageGroups": []string{"base"}}), http.StatusAccepted)
			e.child.setAnswer(pkgRefuse(code))
			before := len(e.audit(t))
			rec := e.send(t, "kid", d.ID)
			f5WantError(t, "refused send", rec, packagesCodeStatus[code], code, pkgrequest.ErrorText(code))
			if n := e.child.count(remote.OpPackagesRequest); n != 1 {
				t.Fatalf("the child got %d requests", n)
			}
			wantAudit(t, "refused send", e.auditSince(t, before), auditOpPackagesSend, "error", "admin", "request="+d.ID+" groups=base")
			e.noChildText(t, rec)
		})
	}
}
