package installcmd

// `envmgr packages pending`, `pending show` and `pending reject` (admin panel
// phase F, section 5; section 12 group 11): the list and its JSON are the
// only stdout, the sweep runs first, ids may be prefixes, the parent's text
// is escaped, reject asks and defaults to no. Fakes only.

import (
	"bytes"
	gocontext "context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/spf13/cobra"
)

// running is a record a person approved and that is installing.
func (p *pendingWorld) running(spec pkgrequest.Spec) pkgrequest.Record {
	p.t.Helper()
	pl := p.plan(spec)
	r := p.record(spec, &pl)
	r.State, r.Rev, r.ApprovedAt = pkgrequest.StateRunning, 3, p.clock().Add(-time.Minute)
	return p.put(r)
}

// The list: the open requests only, after the sweep (an expired one is
// recorded expired and not listed; a running one whose approval died becomes
// stopped_unknown), on stdout and nothing else there; the parent's label
// escaped; --json is one document with every open request.
func TestPendingList(t *testing.T) {
	p := newPendingWorld(t)
	p.bind(hostileLabel, true)
	waiting := p.request(namesSpec("jq", "ripgrep"))
	planning := p.put(p.record(groupsSpec("base"), nil))
	unacked := p.record(namesSpec("fd"), &pkgrequest.Plan{PlanID: strings.Repeat("ab", 32), Items: []pkgrequest.PlanItem{{Name: "fd", Status: pkgrequest.StatusInstall, Manager: "brew", ID: "fd"}}, Steps: pkgrequest.PlanSteps{Install: 1}})
	unacked.ReportedRev = 1
	p.put(unacked)
	old := p.record(namesSpec("git"), nil)
	old.ReceivedAt, old.ExpiresAt = p.clock().Add(-25*time.Hour), p.clock().Add(-time.Hour)
	p.put(old)
	dead := p.running(namesSpec("tmux"))

	res := p.run("pending")
	if res.code != 0 {
		t.Fatalf("pending: %d %q", res.code, res.msg())
	}
	for _, want := range []string{waiting.ID[:8], planning.ID[:8], unacked.ID[:8], "packages jq, ripgrep", "groups base",
		"awaiting_approval", "planning", "(parent has not seen the plan yet)", "admin", `evil\x1b[2J`} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the list lacks %q:\n%s", want, res.stdout)
		}
	}
	for _, not := range []string{old.ID[:8], dead.ID[:8], waiting.ID[8:]} {
		if strings.Contains(res.stdout, not) {
			t.Errorf("the list shows %q:\n%s", not, res.stdout)
		}
	}
	if strings.ContainsAny(res.stdout, "\x1b\a\r\u202e") || strings.Contains(res.stdout, "\nfake: line") {
		t.Fatalf("the parent's label was printed unescaped: %q", res.stdout)
	}
	if strings.Contains(res.stderr, waiting.ID[:8]) || !strings.Contains(res.stderr, "pending approve") {
		t.Fatalf("stderr %q", res.stderr)
	}
	p.stateOf(old.ID, pkgrequest.StateExpired, "")
	p.stateOf(dead.ID, pkgrequest.StateFailed, pkgrequest.ReasonStoppedUnknown)

	res = p.run("pending", "--json")
	var doc struct {
		Version  int `json:"version"`
		Requests []struct {
			ID               string    `json:"id"`
			State            string    `json:"state"`
			PackageGroups    []string  `json:"packageGroups"`
			PackageNames     []string  `json:"packageNames"`
			RequestedBy      string    `json:"requestedBy"`
			ReceivedAt       time.Time `json:"receivedAt"`
			ExpiresAt        time.Time `json:"expiresAt"`
			PlanID           string    `json:"planId"`
			PlanAcknowledged bool      `json:"planAcknowledged"`
		} `json:"requests"`
	}
	dec := json.NewDecoder(strings.NewReader(res.stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil || dec.More() || res.code != 0 {
		t.Fatalf("--json: %d %v\n%s", res.code, err, res.stdout)
	}
	if doc.Version != 1 || len(doc.Requests) != 3 {
		t.Fatalf("doc %+v", doc)
	}
	got := map[string]bool{}
	for _, r := range doc.Requests {
		got[r.ID] = r.PlanAcknowledged
	}
	if ack, ok := got[waiting.ID]; !ok || !ack {
		t.Errorf("waiting: %v %v", ok, ack)
	}
	if ack, ok := got[unacked.ID]; !ok || ack {
		t.Errorf("unacknowledged: %v %v", ok, ack)
	}
	if _, ok := got[planning.ID]; !ok {
		t.Error("planning not listed")
	}
	if strings.Contains(res.stdout, "evil") {
		t.Fatal("--json carries the parent's label")
	}
	p.noInstaller("pending")
}

// No request, no binding, no agent folder: the list says so on stdout and
// --json is an empty list; nothing is created.
func TestPendingListEmpty(t *testing.T) {
	p := newPendingWorld(t)
	if res := p.run("pending"); res.code != 0 || !strings.Contains(res.stdout, "No open package requests from parent \"hub\"") {
		t.Fatalf("empty: %d %q %q", res.code, res.msg(), res.stdout)
	}
	p.dir = filepath.Join(t.TempDir(), "none")
	res := p.run("pending", "--json")
	if res.code != 0 || strings.TrimSpace(res.stdout) != "{\n  \"version\": 1,\n  \"requests\": []\n}" {
		t.Fatalf("no folder: %d %q %q", res.code, res.msg(), res.stdout)
	}
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the agent folder was made: %v", err)
	}
	if res := p.run("pending", "zzz"); res.code == 0 || !strings.Contains(res.msg(), `unknown command "zzz" for "envmgr packages pending"`) {
		t.Fatalf("a typo: %d %q", res.code, res.msg())
	}
}

// show: the stored record and the plan summary on stderr (stdout stays
// empty), by full id or a unique prefix of 8 or more; it writes nothing and
// ends pointing at approve for the full review.
func TestPendingShow(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq", "ripgrep"))
	before := p.storeBytes()
	for _, id := range []string{r.ID, r.ID[:8], strings.ToUpper(r.ID[:12])} {
		res := p.run("pending", "show", id)
		if res.code != 0 || res.stdout != "" {
			t.Fatalf("show %s: %d %q stdout %q", id, res.code, res.msg(), res.stdout)
		}
		for _, want := range []string{r.ID, "requested by:  admin", "packages jq, ripgrep", "awaiting_approval", r.Plan.PlanID,
			"jq", "install", "brew", "the full review, with every command, is shown by `envmgr packages pending approve " + r.ID[:8] + "` before it asks"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("show lacks %q:\n%s", want, res.stderr)
			}
		}
		if strings.Contains(res.stderr, "/opt/homebrew/bin/brew install") {
			t.Fatalf("show printed a command line:\n%s", res.stderr)
		}
	}
	for _, bad := range []string{r.ID[:7], "zzzzzzzz", r.ID + "0", "../../x"} {
		if res := p.run("pending", "show", bad); res.code != 2 || !strings.Contains(res.msg(), "is not a request id") {
			t.Errorf("show %q: %d %q", bad, res.code, res.msg())
		}
	}
	if res := p.run("pending", "show", "ffffffffff"); res.code != 1 || !strings.Contains(res.msg(), "no package request ffffffffff") {
		t.Fatalf("unknown: %d %q", res.code, res.msg())
	}
	// Two ids with the same first 8 characters: the prefix is ambiguous.
	twin := p.record(namesSpec("fd"), nil)
	twin.ID = r.ID[:8] + strings.Repeat("0", 24)
	if twin.ID == r.ID {
		twin.ID = r.ID[:8] + strings.Repeat("1", 24)
	}
	p.put(twin)
	before = p.storeBytes()
	if res := p.run("pending", "show", r.ID[:8]); res.code != 2 || !strings.Contains(res.msg(), "matches 2 package requests") {
		t.Fatalf("ambiguous: %d %q", res.code, res.msg())
	}
	// Past its expiry it shows expired, without writing.
	p.advance(pkgrequest.Expiry)
	res := p.run("pending", "show", r.ID)
	if !strings.Contains(res.stderr, "state:         expired") {
		t.Fatalf("expired:\n%s", res.stderr)
	}
	if !bytes.Equal(before, p.storeBytes()) {
		t.Fatal("show wrote the store")
	}
	p.noInstaller("show")
}

// reject: a terminal, the question (Enter is no), then rejected; a running
// or ended request is refused; nothing is installed.
func TestPendingReject(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq"))
	before := p.storeBytes()

	p.terminal = false
	if res := p.run("pending", "reject", r.ID); res.code != 2 || !strings.Contains(res.msg(), "run this yourself in a terminal on this machine") || len(p.asked) != 0 {
		t.Fatalf("no terminal: %d %q asked %q", res.code, res.msg(), p.asked)
	}
	p.terminal = true
	for _, a := range []answer{{}, {err: prompt.ErrQuit}, {err: prompt.ErrEndOfInput}} {
		p.answers = []answer{a}
		res := p.run("pending", "reject", r.ID[:8])
		if res.code != 0 || !strings.Contains(res.stderr, "Not rejected") {
			t.Fatalf("%v: %d %q", a.err, res.code, res.msg())
		}
	}
	if len(p.asked) != 3 || p.asked[0] != "Reject this request?" || !bytes.Equal(before, p.storeBytes()) {
		t.Fatalf("asked %q; the store changed: %v", p.asked, !bytes.Equal(before, p.storeBytes()))
	}
	p.confirmHook = func(ctx gocontext.Context) (bool, error) {
		c, cancel := gocontext.WithCancel(ctx)
		cancel()
		return false, c.Err()
	}
	if res := p.run("pending", "reject", r.ID); res.code != 130 {
		t.Fatalf("ctrl-c: %d %q", res.code, res.msg())
	}
	p.stateOf(r.ID, pkgrequest.StateAwaitingApproval, "")

	p.yes(1)
	res := p.run("pending", "reject", r.ID)
	if res.code != 0 || !strings.Contains(res.stderr, "Rejected") || res.stdout != "" {
		t.Fatalf("yes: %d %q %q", res.code, res.msg(), res.stdout)
	}
	got := p.stateOf(r.ID, pkgrequest.StateRejected, "")
	if got.Rev != r.Rev+1 || got.FinishedAt.IsZero() {
		t.Fatalf("record %+v", got)
	}
	p.yes(1)
	if res := p.run("pending", "reject", r.ID); res.code != 2 || !strings.Contains(res.msg(), "already ended (rejected") {
		t.Fatalf("again: %d %q", res.code, res.msg())
	}

	// A planning request can be rejected too; a running one cannot.
	planning := p.put(p.record(namesSpec("fd"), nil))
	p.yes(1)
	if res := p.run("pending", "reject", planning.ID); res.code != 0 {
		t.Fatalf("planning: %d %q", res.code, res.msg())
	}
	p.stateOf(planning.ID, pkgrequest.StateRejected, "")
	unlock, err := filelock.TryLock(filepath.Join(p.dir, pkgrequest.RunLockFile)) // its approval is alive
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	run := p.running(namesSpec("ripgrep"))
	p.yes(1)
	if res := p.run("pending", "reject", run.ID); res.code != 2 || !strings.Contains(res.msg(), "only the person in that terminal can stop it") {
		t.Fatalf("running: %d %q", res.code, res.msg())
	}
	p.stateOf(run.ID, pkgrequest.StateRunning, "")
	p.noInstaller("reject")
}

// The pending commands and their help are attached by Attach beside install.
func TestPendingIsAttached(t *testing.T) {
	parent := &cobra.Command{Use: "packages"}
	Attach(parent, Seams{})
	for _, path := range [][]string{{"pending"}, {"pending", "show"}, {"pending", "approve"}, {"pending", "reject"}, {"install"}} {
		if c, _, err := parent.Find(path); err != nil || c.Name() != path[len(path)-1] {
			t.Errorf("%q: %v %v", path, c, err)
		}
	}
}
