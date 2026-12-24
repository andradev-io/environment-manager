package agent

// Admin panel phase F, section 2 and section 12 groups 3 and 11: `envmgr
// agent allow packages` (the disclosure, the parent's label escaped, an
// older hub) and `envmgr agent deny packages`, which also cancels the package
// requests that wait here (grant_removed) and leaves a running install and
// ended requests alone. The dotfiles texts stay as phase E wrote them. The
// parent is a fake over pinned TLS (httptest), the agent folder a temp
// folder.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// The packages disclosure: what the parent may then do, what it never can,
// the read-only note, the refusals and the undo; the question names the
// parent and packages.
func TestAllowPackagesDisclosure(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub-one")
	b.Role = remote.RoleReadOnly
	dir := bound(t, b)
	before := bindingBytes(t, dir)
	tty := &fakeTTY{terminal: true, answer: false}
	out, errOut, err := run(t, tty.deps(dir), "agent", "allow", "packages")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Parent "hub-one"`, "with role ro", "If you allow package requests",
		"list the groups of this machine's package file", "built-in package catalog",
		"ask for groups", "summary of the plan", "results",
		"never install anything without someone approving it here in a", "`envmgr packages pending approve` shows every command first",
		"commands, managers, package files, catalogs, repositories, paths or URLs", "see command lines",
		"read-only role", "can only list the groups", "root, elevated or as a", "envmgr agent deny packages", "panel",
		"the requests that wait here are", "cancelled",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("disclosure lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "dotfiles") {
		t.Errorf("the packages disclosure talks about dotfiles:\n%s", errOut)
	}
	if len(tty.asked) != 1 || tty.asked[0] != `Allow parent "hub-one" to ask this machine for packages?` {
		t.Fatalf("question %q", tty.asked)
	}
	if got := strings.Join(tty.did(), ","); got != "terminal,discard,confirm" {
		t.Fatalf("steps %s", got)
	}
	if out != "" || len(p.announced()) != 0 || !bytes.Equal(before, bindingBytes(t, dir)) || !strings.Contains(errOut, "Not allowed; nothing was sent or changed.") {
		t.Fatalf("declined: stdout %q, %d announces, stderr %q", out, len(p.announced()), errOut)
	}

	// A read-write parent: no read-only note.
	dir = bound(t, p.binding("hub-two"))
	_, errOut, _ = run(t, (&fakeTTY{terminal: true}).deps(dir), "agent", "allow", "packages")
	if strings.Contains(errOut, "read-only role") {
		t.Fatalf("read-write parent:\n%s", errOut)
	}
}

// A parent label with escapes is printed escaped in the packages
// disclosure, the question, the success line and the deny lines.
func TestAllowPackagesEscapesTheLabel(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding(hostileLabel)
	b.Name = "kid\x1b[31m"
	dir := bound(t, b)
	tty := &fakeTTY{terminal: true, answer: false}
	_, errOut, err := run(t, tty.deps(dir), "agent", "allow", "packages")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "the packages disclosure", errOut)
	if strings.Contains(errOut, "\x1b[31m") {
		t.Errorf("the name was printed unescaped: %q", errOut)
	}
	if len(tty.asked) != 1 {
		t.Fatal("no question")
	}
	checkEscaped(t, "the packages question", tty.asked[0])

	_, errOut, err = run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "packages")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "the packages success line", errOut)

	_, errOut, err = run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "packages")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "deny packages", errOut)
}

// The yes path: the parent is told (cap packages, allowed), the allowance
// recorded after its 204, and the success line names packages and the
// approval command, not dotfiles.
func TestAllowPackagesYes(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	dir := bound(t, b)
	out, errOut, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "packages")
	if err != nil {
		t.Fatalf("allow: %v (%s)", err, errOut)
	}
	got := p.announced()
	if len(got) != 1 || got[0].Cap != remote.CapPackages || !got[0].Allowed || got[0].auth != "Bearer "+b.Credential {
		t.Fatalf("announces %+v", got)
	}
	nb := loadBound(t, dir)
	if !nb.Allows(remote.CapPackages) || nb.Allows(remote.CapDotfiles) {
		t.Fatalf("allowances %+v", nb.Allowed)
	}
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	for _, want := range []string{`Allowed: parent "hub" may now ask this machine for packages (since `,
		"Nothing is installed until you approve a request here with `envmgr packages pending approve`.",
		"Undo it with `envmgr agent deny packages`."} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "dotfiles") {
		t.Errorf("the packages texts talk about dotfiles:\n%s", errOut)
	}
}

// A phase E hub knows /v1/agent/caps but not the packages grant and answers
// 400: that is an older parent (the update text), and nothing is written.
// The same 400 for dotfiles stays a plain refusal.
func TestAllowPackagesOlderHub(t *testing.T) {
	p := newFakeParent(t)
	p.set(func(p *fakeParent) {
		p.capsStatus, p.errText = http.StatusBadRequest, "unknown capability \"packages\""
	})
	dir := bound(t, p.binding("hub"))
	before := bindingBytes(t, dir)
	_, _, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "packages")
	if !errors.Is(err, remote.ErrParentTooOld) || err.Error() != "the parent runs an older envmgr; update it first" {
		t.Fatalf("allow packages on a phase E hub: %v", err)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("parent.json was written")
	}
	_, _, err = run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "dotfiles")
	if err == nil || errors.Is(err, remote.ErrParentTooOld) || !strings.Contains(err.Error(), "the allowance was not recorded on this machine") {
		t.Fatalf("allow dotfiles on a 400: %v", err)
	}
	// 404 (a hub before phase E) is the older parent for packages too.
	p.set(func(p *fakeParent) { p.capsStatus = http.StatusNotFound })
	if _, _, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "packages"); !errors.Is(err, remote.ErrParentTooOld) {
		t.Fatalf("404: %v", err)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("parent.json was written")
	}
}

// requests is a request store in dir for binding b with one record in each
// of the given states.
type requests struct {
	t   *testing.T
	st  *pkgrequest.Store
	ids map[string]string // state (or "rejected") to id
}

func newRequestID(t *testing.T) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func storeRequests(t *testing.T, dir string, b *remote.Binding, states ...string) *requests {
	t.Helper()
	r := &requests{t: t, st: remote.PackagesStore(dir), ids: map[string]string{}}
	now := time.Now().UTC()
	at := now.Add(-time.Hour)
	plan := &pkgrequest.Plan{PlanID: strings.Repeat("ab", 32), Items: []pkgrequest.PlanItem{{Name: "jq", Status: pkgrequest.StatusInstall, Manager: "brew", ID: "jq"}}, Steps: pkgrequest.PlanSteps{Install: 1}}
	var recs []pkgrequest.Record
	for _, s := range states {
		rec := pkgrequest.Record{ID: newRequestID(t), BindingID: pkgrequest.BindingIDOf(b.Credential), Rev: 1, State: pkgrequest.StatePlanning,
			Spec: pkgrequest.Spec{Names: []string{"jq"}}, RequestedBy: "admin", ReceivedAt: at, ExpiresAt: at.Add(pkgrequest.Expiry)}
		if s != pkgrequest.StatePlanning {
			rec.Rev, rec.PlannedRev, rec.ReportedRev, rec.PlannedAt, rec.Plan = 2, 2, 2, at.Add(time.Minute), plan
			rec.State = pkgrequest.StateAwaitingApproval
		}
		switch s {
		case pkgrequest.StateRunning:
			rec.State, rec.Rev, rec.ApprovedAt = s, 3, now.Add(-time.Minute)
		case pkgrequest.StateRejected:
			rec.State, rec.Rev, rec.FinishedAt = s, 3, now.Add(-time.Minute)
		}
		r.ids[s] = rec.ID
		recs = append(recs, rec)
	}
	if err := r.st.Update(func(have []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		return append(have, recs...), nil
	}); err != nil {
		t.Fatalf("storing the requests: %v", err)
	}
	return r
}

func (r *requests) state(s string) pkgrequest.Record {
	r.t.Helper()
	rec, err := r.st.Get(r.ids[s])
	if err != nil {
		r.t.Fatal(err)
	}
	return rec
}

// holdRunLock holds the run lock of dir as a live approval does.
func holdRunLock(t *testing.T, dir string) {
	t.Helper()
	unlock, err := filelock.TryLock(filepath.Join(dir, pkgrequest.RunLockFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
}

// deny packages: the allowance goes first, then every request that waits
// (planning, awaiting approval) is cancelled grant_removed, and the count is
// said; a running install (its approval alive) and an ended request are left
// as they were. The parent is told; a parent that cannot be told, is older or
// revoked this machine changes none of that.
func TestDenyPackagesCancelsWaitingRequests(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		down       bool
		is         error
		wantStderr string
	}{
		{name: "told", wantStderr: "The parent was told."},
		{name: "parent down", down: true, wantStderr: "it drops its copy of the grant at the first package request this machine refuses"},
		{name: "older parent", status: http.StatusNotFound, wantStderr: "The parent runs an older envmgr, which has no package requests."},
		{name: "revoked", status: http.StatusUnauthorized, is: remote.ErrRevoked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeParent(t)
			p.set(func(p *fakeParent) { p.capsStatus = tc.status })
			b := p.binding("hub")
			b.Allowed = []remote.LocalAllowance{{Cap: remote.CapPackages, Since: time.Now().Add(-time.Hour).UTC()}}
			dir := bound(t, b)
			holdRunLock(t, dir)
			reqs := storeRequests(t, dir, b, pkgrequest.StatePlanning, pkgrequest.StateAwaitingApproval, pkgrequest.StateRunning, pkgrequest.StateRejected)
			running, rejected := reqs.state(pkgrequest.StateRunning), reqs.state(pkgrequest.StateRejected)
			if tc.down {
				p.srv.Close()
			}
			out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "packages")
			if tc.is != nil {
				if !errors.Is(err, tc.is) {
					t.Fatalf("deny: %v, want %v", err, tc.is)
				}
			} else if err != nil {
				t.Fatalf("deny: %v", err)
			}
			if loadBound(t, dir).Allows(remote.CapPackages) {
				t.Fatal("the packages allowance is still there")
			}
			for _, s := range []string{pkgrequest.StatePlanning, pkgrequest.StateAwaitingApproval} {
				got := reqs.state(s)
				if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonGrantRemoved || got.FinishedAt.IsZero() {
					t.Errorf("the %s request is %s/%s", s, got.State, got.Reason)
				}
			}
			if got := reqs.state(pkgrequest.StateRunning); got.State != pkgrequest.StateRunning || got.Rev != running.Rev {
				t.Errorf("the running request is %s (rev %d, was %d)", got.State, got.Rev, running.Rev)
			}
			if got := reqs.state(pkgrequest.StateRejected); got.State != pkgrequest.StateRejected || got.Rev != rejected.Rev {
				t.Errorf("the ended request was changed: %+v", got)
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			for _, want := range []string{
				`Denied: the local packages allowance was removed; parent "hub" can no longer ask this machine for packages.`,
				"Cancelled 2 waiting package requests (grant_removed).",
				"A package install approved on this machine is still running; it is not stopped (Ctrl-C in its terminal stops it).",
				tc.wantStderr,
			} {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr lacks %q:\n%s", want, errOut)
				}
			}
			if strings.Contains(errOut, "dotfiles") {
				t.Errorf("the packages deny talks about dotfiles:\n%s", errOut)
			}
			if !tc.down {
				if got := p.announced(); len(got) != 1 || got[0].Cap != remote.CapPackages || got[0].Allowed {
					t.Fatalf("announces %+v", got)
				}
			}
		})
	}
}

// deny packages with one waiting request says 1; with none it says so; the
// store is cancelled even when the allowance was already gone (a request
// from before is cancelled all the same).
func TestDenyPackagesCounts(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	dir := bound(t, b)
	storeRequests(t, dir, b, pkgrequest.StateAwaitingApproval)
	_, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "packages")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "packages was not allowed on this machine; nothing to remove here.") || !strings.Contains(errOut, "Cancelled 1 waiting package request (grant_removed).\n") {
		t.Fatalf("one: %q", errOut)
	}
	_, errOut, err = run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "packages")
	if err != nil || !strings.Contains(errOut, "No package request was waiting on this machine.") || strings.Contains(errOut, "still running") {
		t.Fatalf("none: %v %q", err, errOut)
	}
}

// A store that cannot be read is reported after the allowance is gone; the
// removal stands.
func TestDenyPackagesStoreBroken(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	b.Allowed = []remote.LocalAllowance{{Cap: remote.CapPackages, Since: time.Now().Add(-time.Hour).UTC()}}
	dir := bound(t, b)
	if err := os.WriteFile(filepath.Join(dir, pkgrequest.StoreFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "packages")
	if err == nil || !strings.Contains(err.Error(), "the packages allowance was removed, but the waiting package requests could not be cancelled") {
		t.Fatalf("deny: %v", err)
	}
	if loadBound(t, dir).Allows(remote.CapPackages) || !strings.Contains(errOut, "Denied: the local packages allowance was removed") {
		t.Fatalf("the allowance stands: %q", errOut)
	}
}

// deny dotfiles leaves the package requests alone (the store is not even
// written) and says nothing about packages; its texts are phase E's.
func TestDenyDotfilesLeavesPackageRequests(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	b.Allowed = []remote.LocalAllowance{
		{Cap: remote.CapDotfiles, Since: time.Now().Add(-time.Hour).UTC()},
		{Cap: remote.CapPackages, Since: time.Now().Add(-time.Hour).UTC()},
	}
	dir := bound(t, b)
	storeRequests(t, dir, b, pkgrequest.StatePlanning, pkgrequest.StateAwaitingApproval)
	before, err := os.ReadFile(filepath.Join(dir, pkgrequest.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	p.srv.Close()
	_, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "dotfiles")
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, pkgrequest.StoreFile))
	if !bytes.Equal(before, after) {
		t.Fatal("deny dotfiles wrote the package request store")
	}
	if nb := loadBound(t, dir); nb.Allows(remote.CapDotfiles) || !nb.Allows(remote.CapPackages) {
		t.Fatalf("allowances %+v", nb.Allowed)
	}
	for _, want := range []string{
		`Denied: the local dotfiles allowance was removed; parent "hub" can no longer control the dotfiles of this machine.`,
		"; it drops its copy of the grant at the first dotfiles job this machine refuses.",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "package") {
		t.Errorf("deny dotfiles talks about packages:\n%s", errOut)
	}
	// The older-parent line of dotfiles is phase E's too.
	p2 := newFakeParent(t)
	p2.set(func(p *fakeParent) { p.capsStatus = http.StatusNotFound })
	d2 := withAllowance(t, p2.binding("hub"), time.Now().Add(-time.Hour))
	if _, errOut, _ := run(t, (&fakeTTY{}).deps(d2), "agent", "deny", "dotfiles"); !strings.Contains(errOut, "The parent runs an older envmgr, which has no dotfiles control.\n") {
		t.Fatalf("older parent: %q", errOut)
	}
	// The dotfiles success line too.
	p3 := newFakeParent(t)
	d3 := bound(t, p3.binding("hub"))
	if _, errOut, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(d3), "agent", "allow", "dotfiles"); err != nil || !strings.Contains(errOut, `Allowed: parent "hub" may now control the dotfiles of this machine (since `) || strings.Contains(errOut, "package") {
		t.Fatalf("allow dotfiles: %v %q", err, errOut)
	}
}

// The help of allow and deny names both grants.
func TestAllowDenyHelpNamesBothGrants(t *testing.T) {
	root := &cobra.Command{Use: "envmgr"}
	newCommand(&context.EnvContext{}, root, deps{})
	for _, path := range [][]string{{"agent", "allow"}, {"agent", "deny"}} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(cmd.Use, "dotfiles") || !strings.Contains(cmd.Use, "packages") {
			t.Errorf("%s use %q", path[1], cmd.Use)
		}
		for _, want := range []string{"dotfiles", "packages"} {
			if !strings.Contains(cmd.Long, want) {
				t.Errorf("%s help lacks %q", path[1], want)
			}
		}
	}
	allow, _, _ := root.Find([]string{"agent", "allow"})
	if !strings.Contains(allow.Short, "packages") || !strings.Contains(allow.Long, "envmgr packages pending approve") || !strings.Contains(allow.Long, "envmgr agent deny packages") {
		t.Errorf("allow help: %q\n%s", allow.Short, allow.Long)
	}
	deny, _, _ := root.Find([]string{"agent", "deny"})
	if !strings.Contains(deny.Long, "cancels the package") {
		t.Errorf("deny help:\n%s", deny.Long)
	}
}

// A request that a deny could not cancel (the store was busy) must not become
// approvable when the allowance comes back: allow cancels it first. While the
// allowance is there, allowing again leaves the waiting requests alone.
func TestAllowPackagesCancelsLeftovers(t *testing.T) {
	for _, had := range []bool{false, true} {
		p := newFakeParent(t)
		b := p.binding("hub")
		if had {
			b.Allowed = []remote.LocalAllowance{{Cap: remote.CapPackages, Since: time.Now().Add(-time.Hour).UTC()}}
		}
		dir := bound(t, b)
		reqs := storeRequests(t, dir, b, pkgrequest.StateAwaitingApproval)
		_, errOut, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "packages")
		if err != nil {
			t.Fatalf("had %v: allow: %v (%s)", had, err, errOut)
		}
		got := reqs.state(pkgrequest.StateAwaitingApproval)
		said := strings.Contains(errOut, "Cancelled 1 package request(s) left from before the allowance was removed (grant_removed).")
		if had && (got.State != pkgrequest.StateAwaitingApproval || said) {
			t.Errorf("allowing again changed a waiting request: %s/%s\n%s", got.State, got.Reason, errOut)
		}
		if !had && (got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonGrantRemoved || !said) {
			t.Errorf("the left request is %s/%s\n%s", got.State, got.Reason, errOut)
		}
		if !loadBound(t, dir).Allows(remote.CapPackages) {
			t.Errorf("had %v: not allowed", had)
		}
	}
}

// Leftovers that cannot be cancelled refuse the allow before anything is sent.
func TestAllowPackagesStoreBroken(t *testing.T) {
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	if err := os.WriteFile(filepath.Join(dir, pkgrequest.StoreFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "packages")
	if err == nil || !strings.Contains(err.Error(), "could not be cancelled") {
		t.Fatalf("allow: %v", err)
	}
	if loadBound(t, dir).Allows(remote.CapPackages) || len(p.announced()) != 0 {
		t.Fatal("something was sent or allowed")
	}
}
