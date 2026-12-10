package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Fix round 1 of F-5: the web layer's own guard against a child's text, the
// offline and busy rows of group 9 on cancel and options, the not_reached
// outcome of a packages grant removal (group 3), and the 503 of a hub that
// cannot check a request (section 6's table).

// Section 6, Errors: packagesRefusal answers a machine's refusal with the
// code's fixed text whatever Result.Error holds. The hub already replaces
// the child's text (checkHubPackagesAnswer); this pins the web layer's own
// second guard, so a hub that let a text through still never shows it.
func TestF5RefusalNeverPassesChildText(t *testing.T) {
	for code, status := range packagesCodeStatus {
		f := packagesRefusal(remote.Result{Code: code, Error: f5ChildText})
		want := pkgrequest.ErrorText(code)
		if code == remote.CodeInvalidAnswer {
			want = remote.ErrPackagesInvalidAnswer.Error()
		}
		if f.status != status || f.code != code || f.msg != want || f.auditText() != want {
			t.Fatalf("packagesRefusal(%s) = %+v, want %d %q", code, f, status, want)
		}
		if strings.Contains(f.msg+f.auditText()+f.name, "CHILD-SECRET") {
			t.Fatalf("packagesRefusal(%s) passed the child's text on: %+v", code, f)
		}
	}
	// A code no route knows: 502 invalid_answer, the child's text dropped.
	f := packagesRefusal(remote.Result{Code: "made_up", Error: f5ChildText})
	if f.status != http.StatusBadGateway || f.code != remote.CodeInvalidAnswer || strings.Contains(f.msg, "CHILD-SECRET") {
		t.Fatalf("unknown code %+v", f)
	}
	// unknown_package keeps only the name the hub kept, never Error.
	f = packagesRefusal(remote.Result{Code: remote.CodeUnknownPackage, Error: f5ChildText, Packages: &pkgrequest.Answer{Name: "ripgrep"}})
	if f.name != "ripgrep" || f.msg != pkgrequest.ErrorText(remote.CodeUnknownPackage) {
		t.Fatalf("unknown_package %+v", f)
	}

	// The relay errors: an error that wraps a known one with any other text
	// answers the fixed text alone.
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	for _, base := range []error{remote.ErrAgentBusy, remote.ErrAgentOffline, remote.ErrRelayTimeout, remote.ErrNotDelivered, remote.ErrAgentNoPackages, remote.ErrPackagesRequestOpen} {
		f := e.stack.h.packagesRelayErr("kid", remote.Job{Op: remote.OpPackagesCancel}, fmt.Errorf("%w: %s", base, f5ChildText))
		if strings.Contains(f.msg+f.auditText(), "CHILD-SECRET") {
			t.Fatalf("packagesRelayErr(%v) passed the text on: %+v", base, f)
		}
	}
	if strings.Contains(e.webLog.String(), "CHILD-SECRET") {
		t.Fatal("the web log carries the text")
	}
}

// startPkgChild enrolls name (packages allowed) and runs its own fake child
// until the returned stop runs.
func (e *pkgEnv) startPkgChild(t *testing.T, name string) (*pkgChild, func()) {
	t.Helper()
	cred := e.enroll(t, name, remote.RoleReadWrite, true)
	c := &pkgChild{answer: pkgAnswer}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		pkgRunChild(ctx, e.hub.PublicHandler(), cred, remote.Target{Store: &profile.Store{Dir: t.TempDir()}, Role: remote.RoleReadWrite}, c)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the fake child did not stop")
		}
	}
	t.Cleanup(func() { cancel(); <-done })
	waitOnline(t, e.hub, name)
	return c, stop
}

// waitOffline waits until the hub sees name offline.
func waitOffline(t *testing.T, hub *remote.Hub, name string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := hub.Status(); err == nil {
			for _, s := range st {
				if s.Name == name && !s.Online {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never went offline", name)
}

// Groups 9 and 3: a machine with an open request goes offline. Its cancel
// is 409 offline (audited, nothing kept from the attempt), options is 409
// offline, and removing its packages grant reports the open request
// not_reached with one error packages.cancel line (it cancels at the
// machine's next reconcile).
func TestF5OfflineMachineWithAnOpenRequest(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	c, stop := e.startPkgChild(t, "lone")
	open := f5Request(t, "create", e.create(t, "lone", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	stop()
	waitOffline(t, e.hub, "lone")
	cancels := c.count(remote.OpPackagesCancel)

	before := len(e.audit(t))
	rec := e.cancel(t, "lone", open.ID)
	f5WantError(t, "cancel offline", rec, http.StatusConflict, "offline", "agent is offline")
	wantAudit(t, "cancel offline", e.auditSince(t, before), auditOpPackagesCancel, "error", "admin", "request="+open.ID+" names=git")
	f5WantError(t, "options offline", e.do(t, http.MethodPost, pkgPath("lone", "options"), e.sess, "", map[string]any{}, nil), http.StatusConflict, "offline", "agent is offline")
	if l := e.list(t, "lone"); len(l) != 1 || l[0].ID != open.ID || l[0].State != pkgrequest.StatePlanning {
		t.Fatalf("the open request after an offline cancel %+v", l)
	}

	before = len(e.audit(t))
	got := e.removePackages(t, "lone")
	if !got.OK || got.CancelledDrafts == nil || *got.CancelledDrafts != 0 || got.OpenRequest != grantRequestNotReached {
		t.Fatalf("removal on an offline machine %+v", got)
	}
	entries := e.auditSince(t, before)
	if len(entries) != 2 || entries[0].Op != "grants.remove" || entries[0].Result != "ok" {
		t.Fatalf("audit entries %+v", entries)
	}
	wantAudit(t, "the cancel the removal could not relay", entries[1:], auditOpPackagesCancel, "error", "admin", "request="+open.ID+" reason="+pkgrequest.ReasonGrantRemoved)
	if c.count(remote.OpPackagesCancel) != cancels {
		t.Fatal("a cancel reached the offline machine")
	}
	e.noChildText(t, rec)
}

// Group 9: while a dotfiles job runs on the machine, options, a cancel and
// a create answer 409 busy with the hub's dotfiles busy text (nothing
// queued behind it; the create's record is taken back), and a packages
// grant removal reports the open request not_reached.
func TestF5BusyWithADotfilesJob(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	rec, err := e.state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.state.SetLocalCap(rec, remote.CapDotfiles, true); err != nil {
		t.Fatal(err)
	}
	open := f5Request(t, "create", e.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)

	release := e.child.hold()
	defer release()
	first := make(chan error, 1)
	go func() {
		_, err := e.hub.Relay(context.Background(), "kid", remote.Job{Op: remote.OpDotfilesStatus})
		first <- err
	}()
	waitFor(t, "the dotfiles job at the child", func() bool { return e.child.count(remote.OpDotfilesStatus) == 1 })
	busy := remote.DotfilesErrorText(codeBusy)
	jobs := len(e.child.received())

	f5WantError(t, "options while busy", e.do(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil), http.StatusConflict, codeBusy, busy)
	before := len(e.audit(t))
	f5WantError(t, "cancel while busy", e.cancel(t, "kid", open.ID), http.StatusConflict, codeBusy, busy)
	wantAudit(t, "cancel while busy", e.auditSince(t, before), auditOpPackagesCancel, "error", "admin", "request="+open.ID+" names=git")

	before = len(e.audit(t))
	got := e.removePackages(t, "kid")
	if got.OpenRequest != grantRequestNotReached {
		t.Fatalf("removal while busy %+v", got)
	}
	entries := e.auditSince(t, before)
	if len(entries) != 2 {
		t.Fatalf("audit entries %+v", entries)
	}
	wantAudit(t, "the removal's cancel while busy", entries[1:], auditOpPackagesCancel, "error", "admin", "request="+open.ID+" reason="+pkgrequest.ReasonGrantRemoved)
	if n := len(e.child.received()); n != jobs {
		t.Fatalf("%d jobs reached the busy child", n-jobs)
	}
	release()
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("the dotfiles job: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dotfiles job never answered")
	}

	// A create while busy: 409 busy, nothing kept.
	e2 := newPkgEnv(t, remote.RoleReadWrite, true)
	rec2, err := e2.state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	if err := e2.state.SetLocalCap(rec2, remote.CapDotfiles, true); err != nil {
		t.Fatal(err)
	}
	release2 := e2.child.hold()
	defer release2()
	go func() { _, _ = e2.hub.Relay(context.Background(), "kid", remote.Job{Op: remote.OpDotfilesStatus}) }()
	waitFor(t, "the dotfiles job at the child", func() bool { return e2.child.count(remote.OpDotfilesStatus) == 1 })
	before = len(e2.audit(t))
	f5WantError(t, "create while busy", e2.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusConflict, codeBusy, busy)
	wantAudit(t, "create while busy", e2.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	if l := e2.list(t, "kid"); len(l) != 0 {
		t.Fatalf("a refused create was kept: %+v", l)
	}
	if n := e2.child.count(remote.OpPackagesRequest); n != 0 {
		t.Fatalf("the busy child got %d requests", n)
	}
	release2()
}

// Section 6's table: a hub that cannot check a request (its packages mirror
// or the token list cannot be read) answers 503 hub_unavailable with a
// fixed text, audited with that text, and nothing of the error's own text
// (it may name a file) in the answer, the audit or the log.
func TestF5HubCannotCheck(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	d := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)

	// The token list cannot be read: the send is refused (a draft of a
	// token that is gone must never be sent).
	tokens := filepath.Join(e.dir, "tokens.json")
	saved, err := os.ReadFile(tokens)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokens, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(e.audit(t))
	rec := e.send(t, "kid", d.ID)
	f5WantError(t, "send without a token list", rec, http.StatusServiceUnavailable, packagesCodeHubUnavailable, packagesHubUnavailableText)
	a := wantAudit(t, "send without a token list", e.auditSince(t, before), auditOpPackagesSend, "error", "admin", "request="+d.ID)
	if a.Error != packagesHubUnavailableText {
		t.Fatalf("audit %+v", a)
	}
	if err := os.WriteFile(tokens, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("the child got %d jobs", n)
	}

	// The packages mirror cannot be read.
	mirror := filepath.Join(e.dir, "package-requests.json")
	if _, err := os.Stat(mirror); err != nil {
		t.Fatalf("the mirror file: %v", err)
	}
	if err := os.WriteFile(mirror, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	before = len(e.audit(t))
	rec = e.create(t, "kid", map[string]any{"packageNames": []string{"git"}})
	f5WantError(t, "create without a mirror", rec, http.StatusServiceUnavailable, packagesCodeHubUnavailable, packagesHubUnavailableText)
	a = wantAudit(t, "create without a mirror", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	if a.Error != packagesHubUnavailableText {
		t.Fatalf("audit %+v", a)
	}
	rec2 := e.do(t, http.MethodGet, pkgPath("kid", "requests"), e.sess, "", nil, nil)
	f5WantError(t, "list without a mirror", rec2, http.StatusServiceUnavailable, packagesCodeHubUnavailable, packagesHubUnavailableText)
	for _, l := range []string{e.webLog.String(), rec.Body.String(), rec2.Body.String()} {
		if strings.Contains(l, "package-requests") || strings.Contains(l, "tokens.json") || strings.Contains(l, e.dir) {
			t.Fatalf("a file of the hub's state was named: %s", l)
		}
	}
	// Any other error the routes do not know is the same 503.
	f := e.stack.h.packagesRelayErr("kid", remote.Job{Op: remote.OpPackagesRequest}, errors.New("open C:/secret/path: denied"))
	if f.status != http.StatusServiceUnavailable || f.code != packagesCodeHubUnavailable || strings.Contains(f.msg+f.auditText(), "secret") {
		t.Fatalf("unknown error %+v", f)
	}
}
