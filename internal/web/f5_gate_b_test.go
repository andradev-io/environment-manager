package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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

// The machine takes a draft's send but the mirror cannot be read back: the
// 202 still carries the request object built from what is known (machine,
// the machine's state, its message, the spec and who requested it), never
// an object with only its id.
func TestF5SendAnswersTheRequestWhenTheReadbackFails(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	d := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageGroups": []string{"base"}}), http.StatusAccepted)

	release := e.child.hold()
	defer release()
	done := make(chan *httptest.ResponseRecorder, 1)
	r := dfRequest(t, http.MethodPost, pkgPath("kid", "requests", d.ID, "send"), e.newSession(t), "", map[string]any{"totpCode": e.code(t)}, nil)
	go func() { done <- e.serve(r) }()
	waitFor(t, "the child to take the send", func() bool { return e.child.count(remote.OpPackagesRequest) == 1 })
	// The send was committed under the lock; now the mirror turns unreadable
	// before the machine answers.
	mirror := filepath.Join(e.dir, "package-requests.json")
	if err := os.WriteFile(mirror, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	release()
	rec := <-done
	got := f5Request(t, "send with an unreadable mirror", rec, http.StatusAccepted)
	if got.ID != d.ID || got.Machine != "kid" || got.State != pkgrequest.StatePlanning || got.Message == "" ||
		got.RequestedBy != "token:ci" || !reflect.DeepEqual(got.Spec.Groups, []string{"base"}) {
		t.Fatalf("send answered %s", rec.Body.String())
	}
}
