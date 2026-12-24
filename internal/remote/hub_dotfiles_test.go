package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// Hub side of remote dotfiles (admin panel phase E, work package E-3): the
// mirror of the child's allowance (/v1/agent/caps, SetLocalCap, the drop on
// not_granted), one dotfiles job per machine, the two-phase timer, presence
// during a job, the checks of a child's answer, the fixed texts, the events
// and the loopback admin relay's refusal. Every test runs on temp folders
// with fake children; the timers are fired by hand.

const (
	hexA    = "3f2a9c1d0e4b"
	hexB    = "9b1c0d2e3f4a"
	bakName = ".bashrc.envmgr-bak-20261209-101010"
	// dfSentinel is child free text that must never leave the hub.
	dfSentinel = "CHILD-TEXT /home/alice/.ssh/id_ed25519 https://user:hunter2@example.invalid/repo.git"
)

var otherPlanID = strings.Repeat("fedcba9876543210", 4)

// --- a hub driven step by step ---------------------------------------------

// dfHub is a hub that does not listen, with hand-fired timers, a settable
// clock and one enrolled machine "kid" (enrolled through the state, as an
// invite and an enrollment do), so a test plays the poll, the delivery and
// the child's answer itself.
type dfHub struct {
	h     *Hub
	st    *HubState
	n     *captureNotifier
	ft    *fakeTimers
	clock *fakeClock
	logs  *syncBuf
	rec   AgentRecord
	cred  string
}

type dfOpts struct {
	role         Role
	mirror       bool     // the hub's mirror of the dotfiles allowance
	caps         []string // invite caps (default: inventory)
	relayTimeout time.Duration
}

func newDotfilesHub(t *testing.T, o dfOpts) *dfHub {
	t.Helper()
	if o.role == "" {
		o.role = RoleReadWrite
	}
	if o.caps == nil {
		o.caps = []string{CapInventory}
	}
	if o.relayTimeout == 0 {
		o.relayTimeout = 15 * time.Second
	}
	st := NewHubState(filepath.Join(t.TempDir(), "parent"))
	secret, _, err := st.CreateInvite("kid", o.role, time.Hour, o.caps...)
	if err != nil {
		t.Fatal(err)
	}
	rec, cred, err := st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if o.mirror {
		if err := st.SetLocalCap(rec, CapDotfiles, true); err != nil {
			t.Fatal(err)
		}
	}
	d := &dfHub{st: st, n: &captureNotifier{}, ft: &fakeTimers{}, clock: &fakeClock{t: time.Now()}, logs: &syncBuf{}, rec: rec, cred: cred}
	d.h, err = NewHub(HubConfig{
		State: st, Label: "parent-test", Notifier: d.n,
		OfflineAfter: 10 * time.Second, RelayTimeout: o.relayTimeout,
		afterFunc: d.ft.afterFunc, now: d.clock.Now, Logger: log.New(d.logs, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// connect opens a poll of kid and leaves it open: kid is online.
func (d *dfHub) connect() *agentConn { return d.h.pollBegins("kid") }

func (d *dfHub) conn(t *testing.T) *agentConn {
	t.Helper()
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	c := d.h.conns["kid"]
	if c == nil {
		t.Fatal("kid has no connection")
	}
	return c
}

// inHand is kid's dotfiles job in hand ("" when none).
func (d *dfHub) inHand() string {
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	if c := d.h.conns["kid"]; c != nil {
		return c.dotfilesJob
	}
	return ""
}

func (d *dfHub) pendingJobs() int {
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	return len(d.h.jobs)
}

type dfRelayed struct {
	res Result
	err error
}

// relay runs Relay to kid in the background.
func (d *dfHub) relay(ctx context.Context, job Job) <-chan dfRelayed {
	out := make(chan dfRelayed, 1)
	go func() {
		res, err := d.h.Relay(ctx, "kid", job)
		out <- dfRelayed{res, err}
	}()
	return out
}

func got(t *testing.T, ch <-chan dfRelayed) dfRelayed {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the relay did not return")
	}
	return dfRelayed{}
}

func stillWaiting(t *testing.T, ch <-chan dfRelayed) {
	t.Helper()
	select {
	case r := <-ch:
		t.Fatalf("the relay returned early: %+v %v", r.res, r.err)
	case <-time.After(50 * time.Millisecond):
	}
}

func (d *dfHub) timerCount() int {
	d.ft.mu.Lock()
	defer d.ft.mu.Unlock()
	return len(d.ft.timers)
}

// waitTimer waits for an active timer armed for dur, at index from or later,
// and returns it with its index.
func (d *dfHub) waitTimer(t *testing.T, from int, dur time.Duration) (*fakeTimer, int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		d.ft.mu.Lock()
		for i := from; i < len(d.ft.timers); i++ {
			if tm := d.ft.timers[i]; tm.d == dur && !tm.stopped && !tm.fired {
				d.ft.mu.Unlock()
				return tm, i
			}
		}
		d.ft.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("no timer of %v armed", dur)
		}
		time.Sleep(time.Millisecond)
	}
}

// armedSince lists the durations of the active timers armed at index from or
// later.
func (d *dfHub) armedSince(from int) []time.Duration {
	d.ft.mu.Lock()
	defer d.ft.mu.Unlock()
	var out []time.Duration
	for i := from; i < len(d.ft.timers); i++ {
		if tm := d.ft.timers[i]; !tm.stopped && !tm.fired {
			out = append(out, tm.d)
		}
	}
	return out
}

func (d *dfHub) stopped(tm *fakeTimer) bool {
	d.ft.mu.Lock()
	defer d.ft.mu.Unlock()
	return tm.stopped
}

// queued starts a relay of job and waits until the hub queued it (its queue
// wait is armed); it returns the relay and the queue timer's index.
func (d *dfHub) queued(t *testing.T, ctx context.Context, job Job) (<-chan dfRelayed, *fakeTimer, int) {
	t.Helper()
	n0 := d.timerCount()
	ch := d.relay(ctx, job)
	tm, i := d.waitTimer(t, n0, dotfilesQueueWait)
	return ch, tm, i
}

// take plays the poll that hands kid's next queued job to the child.
func (d *dfHub) take(t *testing.T) *pendingJob {
	t.Helper()
	c := d.conn(t)
	select {
	case pj := <-c.queue:
		if !d.h.stillPending(pj) || !d.h.markDelivered(pj) {
			t.Fatalf("job %s is not pending", pj.job.Op)
		}
		return pj
	case <-time.After(5 * time.Second):
		t.Fatal("no job queued")
	}
	return nil
}

// answer posts body as kid's answer to job id and returns the HTTP status.
// It never stops the test, so it may run in another goroutine.
func (d *dfHub) answer(id string, body any) int {
	b, err := json.Marshal(body)
	if err != nil {
		return -1
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/result/"+id, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+d.cred)
	rr := httptest.NewRecorder()
	d.h.PublicHandler().ServeHTTP(rr, req)
	return rr.Code
}

// roundTrip relays job to kid, delivers it and answers it with body.
func (d *dfHub) roundTrip(t *testing.T, job Job, body any) dfRelayed {
	t.Helper()
	ch, _, _ := d.queued(t, context.Background(), job)
	pj := d.take(t)
	if code := d.answer(pj.job.ID, body); code != http.StatusNoContent {
		t.Fatalf("answer to %s: HTTP %d", job.Op, code)
	}
	return got(t, ch)
}

// busyNow fails unless a relay of job to kid is refused at once as busy with
// a dotfiles job (ErrDotfilesBusy, which is an ErrAgentBusy too).
func (d *dfHub) busyNow(t *testing.T, job Job) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := d.h.Relay(ctx, "kid", job); !errors.Is(err, ErrDotfilesBusy) || !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("%s while a dotfiles job is in hand: %v, want ErrDotfilesBusy", job.Op, err)
	}
}

// admitted fails unless a relay of a list to kid is queued (it then waits
// until its context ends).
func (d *dfHub) admitted(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := d.h.Relay(ctx, "kid", Job{Op: OpList}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("list after the dotfiles job: %v, want it queued", err)
	}
}

// adminRelay posts job for kid to the loopback admin relay. The request ends
// after 2 s, so a relay the hub wrongly queues (its timers are fired by hand)
// fails the test at once instead of hanging it.
func (d *dfHub) adminRelay(t *testing.T, job Job) (int, string) {
	t.Helper()
	b, err := json.Marshal(relayRequest{Agent: "kid", Job: job})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/v1/relay", bytes.NewReader(b))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("Authorization", "Bearer admin-token")
	rr := httptest.NewRecorder()
	d.h.AdminHandler("admin-token").ServeHTTP(rr, req)
	var e errorResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &e)
	return rr.Code, e.Error
}

// caps posts body to /v1/agent/caps with cred from ip.
func (d *dfHub) caps(cred, ip, body string) int {
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/caps", strings.NewReader(body))
	req.RemoteAddr = ip + ":4242"
	if cred != "" {
		req.Header.Set("Authorization", "Bearer "+cred)
	}
	rr := httptest.NewRecorder()
	d.h.PublicHandler().ServeHTTP(rr, req)
	return rr.Code
}

func (d *dfHub) agentCaps(t *testing.T) []string {
	t.Helper()
	rec, err := d.st.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	return rec.Caps
}

// noChildText fails when the child's free text reached the hub log or an
// event.
func (d *dfHub) noChildText(t *testing.T, texts ...string) {
	t.Helper()
	logs := d.logs.String()
	for _, s := range texts {
		if strings.Contains(logs, s) {
			t.Fatalf("the hub log holds child text %q:\n%s", s, logs)
		}
	}
	assertNamesOnly(t, d.n, texts...)
}

// --- answers -----------------------------------------------------------------

func goodRepo() *DotfilesRepo {
	return &DotfilesRepo{Git: true, Branch: "main", Head: hexA, Upstream: "origin/main", Ahead: 1, Behind: 2}
}

func dfJob(op string) Job {
	if op == OpDotfilesLink {
		return Job{Op: op, Args: JobArgs{PlanID: testPlanID}}
	}
	return Job{Op: op}
}

// goodAnswer is a valid OK answer to dfJob(op).
func goodAnswer(op string) Result {
	var d *DotfilesResult
	switch op {
	case OpDotfilesStatus:
		d = &DotfilesResult{Registered: true, Repo: goodRepo(), Entries: []DotfilesEntry{
			{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", State: "ok"},
			// Dest is the manifest's own text: it may be absolute.
			{Src: "etc/hosts.local", Dest: "/etc/hosts.local", Name: "hosts.local", State: "missing"},
		}}
	case OpDotfilesPlan:
		d = &DotfilesResult{Registered: true, Repo: goodRepo(), Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{
			{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", State: "conflict", Op: "would-linked", Backup: bakName},
			{Src: "win/profile.ps1", Dest: `$HOME\Documents\profile.ps1`, Target: `~\Documents\profile.ps1`, State: "refused", Op: "failed", Reason: "refused", Failed: true},
			{Src: "vim/.vimrc", Dest: "~/.vimrc", Target: "~/.vimrc", State: "ok", Op: "ok"},
		}}
	case OpDotfilesPull:
		d = &DotfilesResult{Registered: true, Repo: goodRepo(), Pulled: &DotfilesPulled{From: hexA, To: hexB}}
	case OpDotfilesLink:
		d = &DotfilesResult{Registered: true, Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{
			{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", Op: "linked", Backup: bakName},
			{Src: "vim/.vimrc", Dest: "~/.vimrc", Target: "~/.vimrc", Op: "ok"},
		}}
	case OpDotfilesUnlink:
		d = &DotfilesResult{Registered: true, Recorded: 2, Entries: []DotfilesEntry{
			{Src: "bash/.bashrc", Target: "~/.bashrc", Op: "unlinked+restored", Backup: bakName, NewerBackups: 1},
			{Target: "~/.vimrc", Op: "kept", Reason: "copy_kept"},
		}}
	default:
		panic(op)
	}
	return Result{OK: true, Dotfiles: d}
}

// --- validation ----------------------------------------------------------------

func TestDotfilesAnswerAcceptsValidShapes(t *testing.T) {
	type tc struct {
		name string
		job  Job
		res  Result
	}
	var cases []tc
	for _, op := range dotfilesOpsAll {
		cases = append(cases, tc{"ok " + op, dfJob(op), goodAnswer(op)})
		cases = append(cases, tc{"refused " + op, dfJob(op), Result{Code: CodeLocked, Error: dfSentinel}})
		cases = append(cases, tc{"unclassified " + op, dfJob(op), Result{Error: dfSentinel}})
		cases = append(cases, tc{"stopped without entries " + op, dfJob(op), Result{Code: CodeStopped}})
	}
	copyPlan := goodAnswer(OpDotfilesPlan)
	copyPlan.Dotfiles.Mode = DotfilesModeCopy
	copyPlan.Dotfiles.Entries[0].Op = "would-copied"
	cases = append(cases, tc{"copy plan", Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}, copyPlan})

	changed := &DotfilesResult{Registered: true, Repo: goodRepo(), Mode: DotfilesModeLink, PlanID: otherPlanID, Entries: []DotfilesEntry{
		{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", State: "interrupted", Op: "would-complete"},
	}}
	cases = append(cases, tc{"plan changed", dfJob(OpDotfilesLink), Result{Code: CodePlanChanged, Dotfiles: changed}})
	stopped := &DotfilesResult{Registered: true, Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{
		{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", Op: "linked"},
		{Src: "x", Dest: "~/x", Target: "~/x", Op: "failed", Reason: "other", Failed: true},
	}}
	cases = append(cases, tc{"stopped link", dfJob(OpDotfilesLink), Result{Code: CodeStopped, Dotfiles: stopped}})

	dry := &DotfilesResult{Registered: true, Recorded: 3, Entries: []DotfilesEntry{
		{Src: "a", Target: "~/a", Op: "unlinked+would-restore", Backup: "a.envmgr-bak-20261209-101010"},
		{Target: "~/b", Op: "gone+would-restore"},
		{Name: "outside", Op: "unlinked"},
	}}
	cases = append(cases, tc{"dry unlink", Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, Result{OK: true, Dotfiles: dry}})

	unborn := goodAnswer(OpDotfilesPull)
	unborn.Dotfiles.Pulled.From = ""
	unborn.Dotfiles.Repo.Head = ""
	cases = append(cases, tc{"pull from an unborn branch", dfJob(OpDotfilesPull), unborn})
	upToDate := goodAnswer(OpDotfilesPull)
	upToDate.Dotfiles.Pulled.To = hexA
	cases = append(cases, tc{"pull up to date", dfJob(OpDotfilesPull), upToDate})
	notGit := goodAnswer(OpDotfilesStatus)
	notGit.Dotfiles.Repo = &DotfilesRepo{}
	cases = append(cases, tc{"status of a folder that is not git", dfJob(OpDotfilesStatus), notGit})
	noRepoBlock := goodAnswer(OpDotfilesStatus)
	noRepoBlock.Dotfiles.Repo = nil
	cases = append(cases, tc{"status without a repository block (old git)", dfJob(OpDotfilesStatus), noRepoBlock})
	unicode := goodAnswer(OpDotfilesStatus)
	unicode.Dotfiles.Entries[0].Src = "configs/café/.bashrc"
	unicode.Dotfiles.Repo.Branch = "feature/ünï"
	cases = append(cases, tc{"printable unicode", dfJob(OpDotfilesStatus), unicode})

	for _, c := range cases {
		out, err := checkDotfilesAnswer(c.job, c.res)
		if err != nil {
			t.Fatalf("%s: refused: %v", c.name, err)
		}
		if out.OK != c.res.OK || out.Code != c.res.Code || out.Dotfiles != c.res.Dotfiles {
			t.Fatalf("%s: passed on %+v", c.name, out)
		}
		if c.res.OK && out.Error != "" || !c.res.OK && out.Error != DotfilesErrorText(c.res.Code) {
			t.Fatalf("%s: error text %q", c.name, out.Error)
		}
	}
}

func TestDotfilesAnswerRefusesHostileShapes(t *testing.T) {
	entry := func(op string, f func(e *DotfilesEntry)) func(*Result) {
		return func(r *Result) { f(&r.Dotfiles.Entries[0]) }
	}
	long := strings.Repeat("x", 2048)
	type tc struct {
		name string
		op   string
		f    func(*Result)
	}
	cases := []tc{
		// limits
		{"501 entries", OpDotfilesStatus, func(r *Result) {
			r.Dotfiles.Entries = make([]DotfilesEntry, dotfilesMaxEntries+1)
			for i := range r.Dotfiles.Entries {
				r.Dotfiles.Entries[i] = DotfilesEntry{Src: "a", State: "ok"}
			}
		}},
		{"a 2-KB string", OpDotfilesStatus, entry(OpDotfilesStatus, func(e *DotfilesEntry) { e.Dest = long })},
		{"over 512 KiB", OpDotfilesStatus, func(r *Result) {
			field := strings.Repeat("y", 1000)
			r.Dotfiles.Entries = nil
			for i := 0; i < dotfilesMaxEntries; i++ {
				r.Dotfiles.Entries = append(r.Dotfiles.Entries, DotfilesEntry{Src: field, Dest: field, State: "ok"})
			}
		}},
		// printable
		{"escape in dest", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Dest = "~/.bashrc\x1b[2J" })},
		{"newline in src", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = "a\nb" })},
		{"bidi override in target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = "~/a\u202eb" })},
		{"invalid UTF-8 in name", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Entries[1].Name = "bad\xff" }},
		{"escape in branch", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Branch = "main\x07" }},
		// enums
		{"unknown state", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.State = "exploded" })},
		{"unknown op", OpDotfilesLink, entry("", func(e *DotfilesEntry) { e.Op = "deleted" })},
		{"unknown reason", OpDotfilesLink, entry("", func(e *DotfilesEntry) { e.Reason = "because" })},
		{"unknown mode", OpDotfilesPlan, func(r *Result) { r.Dotfiles.Mode = "hardlink" }},
		// plan id
		{"short plan id", OpDotfilesPlan, func(r *Result) { r.Dotfiles.PlanID = testPlanID[:63] }},
		{"upper-case plan id", OpDotfilesPlan, func(r *Result) { r.Dotfiles.PlanID = strings.ToUpper(testPlanID) }},
		{"plan without a plan id", OpDotfilesPlan, func(r *Result) { r.Dotfiles.PlanID = "" }},
		{"plan without a mode", OpDotfilesPlan, func(r *Result) { r.Dotfiles.Mode = "" }},
		{"link without a plan id", OpDotfilesLink, func(r *Result) { r.Dotfiles.PlanID = "" }},
		// target
		{"absolute target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = "/home/alice/.bashrc" })},
		{"drive target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = `C:\Users\alice\.bashrc` })},
		{"unc target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = `\\host\share\x` })},
		{"target without ~", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = "home/.bashrc" })},
		{"bare ~ target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = "~" })},
		{"~user target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = "~root/.bashrc" })},
		{"target climbing out", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = "~/../../etc/passwd" })},
		{"target climbing out, backslash", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Target = `~\..\x` })},
		{"name next to a target", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Name = "x" })},
		// src
		{"absolute src", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = "/x" })},
		{"backslash src", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = `\x` })},
		{"unc src", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = `\\host\share` })},
		{"drive src", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = "C:x" })},
		{"src ..", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = ".." })},
		{"src climbing out", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = "a/../../b" })},
		{"src climbing out, backslash", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Src = `a\..\..\b` })},
		// upstream and hex
		{"upstream URL", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Upstream = "https://example.invalid/r.git" }},
		{"upstream scp form", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Upstream = "git@example.invalid:a/b" }},
		{"upstream with @", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Upstream = "user@origin/main" }},
		{"upstream with backslash", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Upstream = `origin\main` }},
		{"long head", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Head = hexA + hexB }},
		{"upper-case head", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Head = strings.ToUpper(hexA) }},
		{"git state of a non-git folder", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Git = false }},
		{"negative behind", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Repo.Behind = -1 }},
		{"pull without pulled", OpDotfilesPull, func(r *Result) { r.Dotfiles.Pulled = nil }},
		{"pulled to empty", OpDotfilesPull, func(r *Result) { r.Dotfiles.Pulled.To = "" }},
		{"pulled from not hex", OpDotfilesPull, func(r *Result) { r.Dotfiles.Pulled.From = "zzzzzzzzzzzz" }},
		{"pull with entries", OpDotfilesPull, func(r *Result) { r.Dotfiles.Entries = []DotfilesEntry{{Src: "a"}} }},
		// fields on the wrong op
		{"op on a status entry", OpDotfilesStatus, entry("", func(e *DotfilesEntry) { e.Op = "ok" })},
		{"plan entry without a state", OpDotfilesPlan, entry("", func(e *DotfilesEntry) { e.State = "" })},
		{"real op in a plan", OpDotfilesPlan, entry("", func(e *DotfilesEntry) { e.Op = "linked" })},
		{"dry-run op in a link", OpDotfilesLink, entry("", func(e *DotfilesEntry) { e.Op = "would-linked" })},
		{"unlink op in a link", OpDotfilesLink, entry("", func(e *DotfilesEntry) { e.Op = "unlinked" })},
		{"dest on unlink", OpDotfilesUnlink, entry("", func(e *DotfilesEntry) { e.Dest = "~/.bashrc" })},
		{"link op in an unlink", OpDotfilesUnlink, entry("", func(e *DotfilesEntry) { e.Op = "linked" })},
		{"newer backups on a link", OpDotfilesLink, entry("", func(e *DotfilesEntry) { e.NewerBackups = 2 })},
		{"negative newer backups", OpDotfilesUnlink, entry("", func(e *DotfilesEntry) { e.NewerBackups = -1 })},
		{"recorded on a status", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Recorded = 1 }},
		{"negative recorded", OpDotfilesUnlink, func(r *Result) { r.Dotfiles.Recorded = -1 }},
		{"repo on a link", OpDotfilesLink, func(r *Result) { r.Dotfiles.Repo = goodRepo() }},
		{"repo on an unlink", OpDotfilesUnlink, func(r *Result) { r.Dotfiles.Repo = goodRepo() }},
		{"mode on a status", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Mode = DotfilesModeLink }},
		{"plan id on a pull", OpDotfilesPull, func(r *Result) { r.Dotfiles.PlanID = testPlanID }},
		{"pulled on a status", OpDotfilesStatus, func(r *Result) { r.Dotfiles.Pulled = &DotfilesPulled{From: hexA, To: hexB} }},
		// outcome
		{"OK with a code", OpDotfilesStatus, func(r *Result) { r.Code = CodeLocked }},
		{"OK without a block", OpDotfilesStatus, func(r *Result) { r.Dotfiles = nil }},
		{"refusal with a block", OpDotfilesStatus, func(r *Result) { r.OK, r.Code = false, CodeLocked }},
		{"unknown code", OpDotfilesStatus, func(r *Result) { r.OK, r.Code, r.Dotfiles = false, "oops", nil }},
		{"child sends invalid_answer", OpDotfilesStatus, func(r *Result) { r.OK, r.Code, r.Dotfiles = false, CodeInvalidAnswer, nil }},
		{"child sends secret_profile", OpDotfilesStatus, func(r *Result) { r.OK, r.Code, r.Dotfiles = false, CodeSecretProfile, nil }},
		{"plan_changed on a status", OpDotfilesStatus, func(r *Result) { r.OK, r.Code = false, CodePlanChanged }},
		{"plan_changed without a plan", OpDotfilesLink, func(r *Result) { r.OK, r.Code, r.Dotfiles = false, CodePlanChanged, nil }},
		// blocks of other operations
		{"value", OpDotfilesStatus, func(r *Result) { r.Value = dfSentinel }},
		{"profiles", OpDotfilesStatus, func(r *Result) { r.Profiles = []string{} }},
		{"profile", OpDotfilesStatus, func(r *Result) { r.Profile = &profile.Profile{Name: "dev"} }},
		{"hosts", OpDotfilesStatus, func(r *Result) { r.Hosts = &HostsResult{} }},
		{"inventory", OpDotfilesStatus, func(r *Result) { r.Inventory = &InventoryResult{} }},
		{"notFound", OpDotfilesStatus, func(r *Result) { r.NotFound = true }},
	}
	for _, bad := range []string{"/x", `\x`, `\\host\share`, "C:x", "..", ".", "a/b", `a\b`, "a:b"} {
		cases = append(cases,
			tc{"name " + bad, OpDotfilesStatus, func(r *Result) { r.Dotfiles.Entries[1].Name = bad }},
			tc{"backup " + bad, OpDotfilesLink, entry("", func(e *DotfilesEntry) { e.Backup = bad })},
		)
	}
	for _, c := range cases {
		res := goodAnswer(c.op)
		c.f(&res)
		if err := ValidateDotfilesResult(c.op, res); !errors.Is(err, errInvalidDotfilesAnswer) {
			t.Fatalf("%s: ValidateDotfilesResult %v, want a refusal", c.name, err)
		}
		out, err := checkDotfilesAnswer(dfJob(c.op), res)
		if err == nil || out.OK || out.Code != CodeInvalidAnswer || out.Error != DotfilesErrorText(CodeInvalidAnswer) || out.Dotfiles != nil || out.Value != "" {
			t.Fatalf("%s: passed on %+v (%v)", c.name, out, err)
		}
		// The refusal names fields and positions, never what the child sent.
		for _, s := range []string{dfSentinel, "hunter2", "/home/alice", "exploded", "example.invalid", "because", "hardlink"} {
			if strings.Contains(err.Error(), s) {
				t.Fatalf("%s: the refusal quotes the answer: %v", c.name, err)
			}
		}
	}
	if err := ValidateDotfilesResult(OpList, Result{OK: true}); err == nil {
		t.Fatal("an answer to a list was checked as a dotfiles answer")
	}
}

// The answer is checked against the job it answers, too.
func TestDotfilesAnswerMatchesItsJob(t *testing.T) {
	copyPlan := Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}
	copyLink := Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID, Copy: true}}
	sameAsAsked := &DotfilesResult{Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{{Src: "a", State: "missing", Op: "would-linked"}}}
	dryRestored := goodAnswer(OpDotfilesUnlink) // "unlinked+restored"
	realWould := goodAnswer(OpDotfilesUnlink)
	realWould.Dotfiles.Entries[0].Op = "unlinked+would-restore"
	otherLink := goodAnswer(OpDotfilesLink)
	otherLink.Dotfiles.PlanID = otherPlanID
	stoppedOther := &DotfilesResult{PlanID: otherPlanID}
	for _, c := range []struct {
		name string
		job  Job
		res  Result
	}{
		{"link-mode plan for a copy plan", copyPlan, goodAnswer(OpDotfilesPlan)},
		{"link-mode link for a copy link", copyLink, goodAnswer(OpDotfilesLink)},
		{"a link that names another plan id", dfJob(OpDotfilesLink), otherLink},
		{"a stopped link that names another plan id", dfJob(OpDotfilesLink), Result{Code: CodeStopped, Dotfiles: stoppedOther}},
		{"plan_changed with the plan id it was given", dfJob(OpDotfilesLink), Result{Code: CodePlanChanged, Dotfiles: sameAsAsked}},
		{"a dry-run unlink that restored", Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, dryRestored},
		{"a real unlink that would restore", dfJob(OpDotfilesUnlink), realWould},
	} {
		if err := ValidateDotfilesResult(c.job.Op, c.res); err != nil {
			t.Fatalf("%s: the shape alone is refused: %v", c.name, err)
		}
		if out, err := checkDotfilesAnswer(c.job, c.res); !errors.Is(err, errInvalidDotfilesAnswer) || out.Code != CodeInvalidAnswer {
			t.Fatalf("%s: %+v %v", c.name, out, err)
		}
	}
}

// The per-run op lists of the checks are exactly the proto's op list.
func TestDotfilesCheckOpListsCoverTheProto(t *testing.T) {
	union := map[string]bool{}
	for _, list := range [][]string{dotfilesPlanOps, dotfilesLinkOps, dotfilesUnlinkOps} {
		for _, op := range list {
			if !isDotfilesOp(op) {
				t.Fatalf("op %q is not in the proto", op)
			}
			union[op] = true
		}
	}
	for _, op := range dotfilesOps {
		if !union[op] {
			t.Fatalf("proto op %q is accepted by no kind of run", op)
		}
	}
	for _, op := range dotfilesPlanOps {
		if isDotfilesChangeOp(op) {
			t.Fatalf("plan op %q counts as a change", op)
		}
	}
}

// Every code has its own fixed text, short enough for operation.failed and
// free of control characters; anything else gets one generic text.
func TestDotfilesErrorTexts(t *testing.T) {
	seen := map[string]string{}
	codes := append(slices.Clone(dotfilesCodes), CodeInvalidAnswer, dotfilesCodeBusy, dotfilesCodeNotDelivered, dotfilesCodeTimeout, dotfilesCodeOffline, dotfilesCodeNotFound)
	for _, code := range codes {
		text := DotfilesErrorText(code)
		if text == "" || text == dotfilesGenericError {
			t.Fatalf("%s has no text of its own", code)
		}
		if len(text) > maxEventErrorBytes || cleanText(text, maxEventErrorBytes) != text {
			t.Fatalf("%s: text would be cut or cleaned in operation.failed: %q", code, text)
		}
		if other, dup := seen[text]; dup {
			t.Fatalf("%s and %s share a text", code, other)
		}
		seen[text] = code
	}
	if len(dotfilesErrorTexts) != len(codes) {
		t.Fatalf("%d texts for %d codes", len(dotfilesErrorTexts), len(codes))
	}
	for _, code := range []string{"", "oops", CodeSecretProfile, CodePermissionDenied} {
		if DotfilesErrorText(code) != dotfilesGenericError {
			t.Fatalf("%q: %q", code, DotfilesErrorText(code))
		}
	}
	if DotfilesErrorText(CodePlanChanged) != "the plan changed; review the new plan" {
		t.Fatalf("plan_changed: %q", DotfilesErrorText(CodePlanChanged))
	}
	if !strings.Contains(DotfilesErrorText(CodeUnknownOperation), "update envmgr on this machine") ||
		!strings.Contains(DotfilesErrorText(CodeNotGranted), "envmgr agent allow dotfiles") {
		t.Fatal("texts lost their hint")
	}
	// The web layer's own codes for an offline or unknown machine have texts
	// that say so, not the generic "failed on the machine" one.
	if !strings.Contains(DotfilesErrorText("offline"), "offline") || !strings.Contains(DotfilesErrorText("not_found"), "not found") {
		t.Fatalf("offline %q, not_found %q", DotfilesErrorText("offline"), DotfilesErrorText("not_found"))
	}
}

// --- relay: grant, role, admission ----------------------------------------------

// The hub refuses before anything is queued: no mirror (also with the machine
// polling), the read-only role for every op but status, an invalid job, an
// offline machine. None of these fires an event or arms a timer.
func TestDotfilesRelayRefusedBeforeQueueing(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	d.connect()
	n0 := d.timerCount()
	for _, op := range dotfilesOpsAll {
		if _, err := d.h.Relay(context.Background(), "kid", dfJob(op)); !errors.Is(err, ErrAgentNoDotfiles) {
			t.Fatalf("%s without the mirror: %v", op, err)
		}
	}
	if len(d.conn(t).queue) != 0 || d.pendingJobs() != 0 || d.timerCount() != n0 {
		t.Fatal("a refused job was queued")
	}

	ro := newDotfilesHub(t, dfOpts{role: RoleReadOnly, mirror: true})
	ro.connect()
	for _, op := range []string{OpDotfilesPlan, OpDotfilesPull, OpDotfilesLink, OpDotfilesUnlink} {
		if _, err := ro.h.Relay(context.Background(), "kid", dfJob(op)); !errors.Is(err, ErrAgentReadOnly) {
			t.Fatalf("%s on a read-only machine: %v", op, err)
		}
	}
	dry := Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}
	if _, err := ro.h.Relay(context.Background(), "kid", dry); !errors.Is(err, ErrAgentReadOnly) {
		t.Fatalf("dry unlink on a read-only machine: %v", err)
	}
	// Status needs only the grant: it is queued.
	ch, queue, _ := ro.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	ro.ft.fire(queue)
	if r := got(t, ch); !errors.Is(r.err, ErrNotDelivered) {
		t.Fatalf("status on a read-only machine: %v", r.err)
	}

	for _, j := range []Job{
		{Op: OpDotfilesStatus, Args: JobArgs{Profile: "dev"}},
		{Op: OpDotfilesLink, Args: JobArgs{PlanID: "../../etc"}},
		{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true, Copy: true}},
		{Op: "dotfiles.clone"},
	} {
		if _, err := d.h.Relay(context.Background(), "kid", j); err == nil || errors.Is(err, ErrAgentNoDotfiles) {
			t.Fatalf("%+v: %v, want the job refused as invalid first", j, err)
		}
	}

	off := newDotfilesHub(t, dfOpts{mirror: true}) // never polled
	if _, err := off.h.Relay(context.Background(), "kid", dfJob(OpDotfilesStatus)); !errors.Is(err, ErrAgentOffline) {
		t.Fatalf("offline: %v", err)
	}
	for _, h := range []*dfHub{d, ro, off} {
		for _, ev := range h.n.all() {
			if ev.event != "machine.online" {
				t.Fatalf("a refusal fired %s", ev.event)
			}
		}
	}
}

// One dotfiles job per machine (decision 18): while one is in hand, queued
// or delivered, every other relay to the machine is refused at once as busy
// and nothing is queued; the loopback admin relay answers 409. Once it is
// answered, the machine takes relays again.
func TestDotfilesOneJobPerMachine(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesLink))
	others := []Job{
		dfJob(OpDotfilesStatus), dfJob(OpDotfilesPull), dfJob(OpDotfilesLink),
		{Op: OpList},
		{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "A", Value: ptr("1")}},
		{Op: OpReveal, Args: JobArgs{Profile: "dev", Var: "A"}},
		{Op: OpInventory},
	}
	for _, j := range others {
		d.busyNow(t, j)
	}
	if n := len(d.conn(t).queue); n != 1 || d.pendingJobs() != 1 {
		t.Fatalf("queue %d, pending %d: a refused job was queued", n, d.pendingJobs())
	}
	if code, msg := d.adminRelay(t, Job{Op: OpList}); code != http.StatusConflict || msg != ErrDotfilesBusy.Error() {
		t.Fatalf("admin relay while busy: %d %q", code, msg)
	}

	pj := d.take(t)
	for _, j := range others {
		d.busyNow(t, j)
	}
	if code := d.answer(pj.job.ID, goodAnswer(OpDotfilesLink)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	if r := got(t, ch); r.err != nil || !r.res.OK {
		t.Fatalf("link: %+v %v", r.res, r.err)
	}
	if d.inHand() != "" {
		t.Fatal("the machine still has the job in hand")
	}
	d.admitted(t)
}

// The loopback admin relay refuses every dotfiles op (decision 19): no side
// door around the panel's TOTP re-check. Nothing is queued.
func TestAdminRelayRefusesDotfiles(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	n0 := d.timerCount()
	for _, op := range append(slices.Clone(dotfilesOpsAll), "dotfiles.clone") {
		code, msg := d.adminRelay(t, dfJob(op))
		if code != http.StatusBadRequest || msg != "dotfiles operations are only available from the panel" {
			t.Fatalf("%s through the admin relay: %d %q", op, code, msg)
		}
	}
	if len(d.conn(t).queue) != 0 || d.pendingJobs() != 0 || d.timerCount() != n0 {
		t.Fatal("the admin relay queued a dotfiles job")
	}
}

// --- relay: the two-phase timer ----------------------------------------------------

// A dotfiles job waits at most dotfilesQueueWait in the queue; its run
// timeout (per op) starts at delivery, never before.
func TestDotfilesTwoPhaseTimer(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	job := Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}
	ch, queue, qi := d.queued(t, context.Background(), job)
	if armed := d.armedSince(qi + 1); len(armed) != 0 {
		t.Fatalf("timers armed before delivery: %v", armed)
	}
	pj := d.take(t)
	run, _ := d.waitTimer(t, qi+1, dotfilesRunTimeout(OpDotfilesPlan))
	waitFor(t, func() bool { return d.stopped(queue) })
	ans := goodAnswer(OpDotfilesPlan)
	ans.Dotfiles.Mode = DotfilesModeCopy
	ans.Dotfiles.Entries[0].Op = "would-copied"
	if code := d.answer(pj.job.ID, ans); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	r := got(t, ch)
	if r.err != nil || !r.res.OK || r.res.Error != "" || r.res.Dotfiles == nil || r.res.Dotfiles.PlanID != testPlanID || r.res.Dotfiles.Mode != DotfilesModeCopy {
		t.Fatalf("plan: %+v %v", r.res, r.err)
	}
	if !d.stopped(run) || d.inHand() != "" {
		t.Fatal("the job is not over")
	}
	wantEvents(t, d.n, "kid", "machine.online") // a plan fires nothing
}

// Each op gets its own run timeout from delivery. A timeout of a job that may
// change the machine reports operation.failed "no answer"; a status, a plan
// and a dry run report nothing.
func TestDotfilesRunTimeoutPerOp(t *testing.T) {
	for _, c := range []struct {
		job      Job
		reported bool
	}{
		{dfJob(OpDotfilesStatus), false},
		{dfJob(OpDotfilesPlan), false},
		{Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, false},
		{dfJob(OpDotfilesPull), true},
		{dfJob(OpDotfilesLink), true},
		{dfJob(OpDotfilesUnlink), true},
	} {
		d := newDotfilesHub(t, dfOpts{mirror: true})
		d.connect()
		ch, _, qi := d.queued(t, context.Background(), c.job)
		d.take(t)
		run, _ := d.waitTimer(t, qi+1, dotfilesRunTimeout(c.job.Op))
		stillWaiting(t, ch)
		d.ft.fire(run)
		if r := got(t, ch); !errors.Is(r.err, ErrRelayTimeout) {
			t.Fatalf("%s: %v", c.job.Op, r.err)
		}
		failed := d.n.of("operation.failed", "kid")
		if !c.reported {
			if len(failed) != 0 {
				t.Fatalf("%s (dryRun %v) reported a timeout: %+v", c.job.Op, c.job.Args.DryRun, failed)
			}
		} else if len(failed) != 1 || !sameFields(failed[0].fields, map[string]string{"machine": "kid", "op": c.job.Op, "error": errNoAnswer}) {
			t.Fatalf("%s: operation.failed %+v", c.job.Op, failed)
		}
		if d.n.count("dotfiles.changed", "kid") != 0 || d.inHand() != "" {
			t.Fatalf("%s: changed event or job still in hand", c.job.Op)
		}
		d.admitted(t)
	}
}

// A job no poll took within the queue wait is withdrawn: ErrNotDelivered,
// and the poll that comes later never hands it over. No run timeout was ever
// armed and nothing is reported.
func TestDotfilesNotDelivered(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ch, queue, qi := d.queued(t, context.Background(), dfJob(OpDotfilesPull))
	d.ft.fire(queue)
	r := got(t, ch)
	if !errors.Is(r.err, ErrNotDelivered) || r.res.OK || r.res.Code != "" {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	select {
	case pj := <-d.conn(t).queue:
		if d.h.stillPending(pj) || d.h.markDelivered(pj) {
			t.Fatal("a withdrawn job was handed to the child")
		}
	default:
		t.Fatal("the job left the queue without a poll")
	}
	if armed := d.armedSince(qi); len(armed) != 0 {
		t.Fatalf("timers armed: %v", armed)
	}
	wantEvents(t, d.n, "kid", "machine.online")
	if d.inHand() != "" || d.pendingJobs() != 0 {
		t.Fatal("the withdrawn job still holds the machine")
	}
	d.admitted(t)
}

// A job delivered just as its queue wait ends gets the full run timeout.
func TestDotfilesDeliveredAtTheQueueDeadline(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ch, queue, qi := d.queued(t, context.Background(), dfJob(OpDotfilesLink))
	pj := d.take(t)
	d.ft.fire(queue) // races the delivery signal; either way the job was delivered
	run, _ := d.waitTimer(t, qi+1, dotfilesRunTimeout(OpDotfilesLink))
	stillWaiting(t, ch)
	if code := d.answer(pj.job.ID, goodAnswer(OpDotfilesLink)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	if r := got(t, ch); r.err != nil || !r.res.OK {
		t.Fatalf("link: %+v %v", r.res, r.err)
	}
	if !d.stopped(run) {
		t.Fatal("the run timer was not stopped")
	}
}

// A poll that refuses the child (revoked) before handing the job over ends
// the relay with ErrNotDelivered: nothing ran.
func TestDotfilesRefusedPollIsNotDelivered(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesUnlink))
	pj := <-d.conn(t).queue
	d.h.finish(pj, Result{Error: "agent not authorized (revoked, or the parent could not check it)"})
	if r := got(t, ch); !errors.Is(r.err, ErrNotDelivered) {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	wantEvents(t, d.n, "kid", "machine.online")
	if d.inHand() != "" {
		t.Fatal("job still in hand")
	}
}

// A relay whose caller stops waiting after delivery returns at once, but the
// machine stays busy until the child answers (the answer is still taken and
// fires its events) or the run timeout ends the job. Before delivery the job
// is withdrawn and the machine is free at once.
func TestDotfilesCancelledRelay(t *testing.T) {
	// Cancelled after delivery, then answered.
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ctx, cancel := context.WithCancel(context.Background())
	ch, _, qi := d.queued(t, ctx, dfJob(OpDotfilesPull))
	pj := d.take(t)
	d.waitTimer(t, qi+1, dotfilesRunTimeout(OpDotfilesPull))
	cancel()
	if r := got(t, ch); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("cancelled relay: %v", r.err)
	}
	d.busyNow(t, Job{Op: OpList})
	if code := d.answer(pj.job.ID, goodAnswer(OpDotfilesPull)); code != http.StatusNoContent {
		t.Fatalf("the answer after the caller left: HTTP %d", code)
	}
	waitFor(t, func() bool { return d.inHand() == "" })
	if got := d.n.of("dotfiles.changed", "kid"); len(got) != 1 {
		t.Fatalf("dotfiles.changed: %+v", got)
	}
	d.admitted(t)

	// Cancelled after delivery, never answered: the run timeout ends it.
	d = newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ctx, cancel = context.WithCancel(context.Background())
	ch, _, qi = d.queued(t, ctx, dfJob(OpDotfilesLink))
	d.take(t)
	cancel()
	if r := got(t, ch); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("cancelled relay: %v", r.err)
	}
	d.busyNow(t, dfJob(OpDotfilesStatus))
	run, _ := d.waitTimer(t, qi+1, dotfilesRunTimeout(OpDotfilesLink))
	d.ft.fire(run)
	waitFor(t, func() bool { return d.inHand() == "" })
	if failed := d.n.of("operation.failed", "kid"); len(failed) != 1 || failed[0].fields["error"] != errNoAnswer {
		t.Fatalf("operation.failed: %+v", failed)
	}

	// Cancelled before delivery: withdrawn, never handed over.
	d = newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ctx, cancel = context.WithCancel(context.Background())
	ch, _, _ = d.queued(t, ctx, dfJob(OpDotfilesStatus))
	cancel()
	if r := got(t, ch); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("cancelled relay: %v", r.err)
	}
	if d.inHand() != "" {
		t.Fatal("a withdrawn job holds the machine")
	}
	if pj := <-d.conn(t).queue; d.h.markDelivered(pj) {
		t.Fatal("a withdrawn job was handed over")
	}
	wantEvents(t, d.n, "kid", "machine.online")
}

// --- presence during a job -----------------------------------------------------------

// The child does not poll while it runs a dotfiles job: the machine stays
// online with no machine.offline for as long as the job is in hand, and the
// offline check starts again when the job is over.
func TestDotfilesPresenceDuringLongJob(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	c := d.connect()
	ch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesLink))
	pj := d.take(t)
	n1 := d.timerCount()
	d.h.pollEnds("kid", c) // the poll that delivered the job ends
	offline, _ := d.waitTimer(t, n1, 10*time.Second)
	d.clock.add(time.Minute)
	d.ft.fire(offline)
	wantEvents(t, d.n, "kid", "machine.online")
	if st, err := d.h.Status(); err != nil || len(st) != 1 || !st[0].Online {
		t.Fatalf("status during the job: %+v %v", st, err)
	}

	// Answered: the job counts as the last sign of life.
	n2 := d.timerCount()
	if code := d.answer(pj.job.ID, goodAnswer(OpDotfilesLink)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	got(t, ch)
	again, _ := d.waitTimer(t, n2, 10*time.Second)
	if st, _ := d.h.Status(); !st[0].Online {
		t.Fatal("offline right after the job")
	}
	d.ft.fire(again)
	wantEvents(t, d.n, "kid", "machine.online", "dotfiles.changed", "machine.offline")
}

// A child that dies during a job is reported machine.offline once,
// OfflineAfter after the job ended (its run timeout).
func TestDotfilesChildDiesDuringJob(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	c := d.connect()
	ch, _, qi := d.queued(t, context.Background(), dfJob(OpDotfilesPull))
	d.take(t)
	n1 := d.timerCount()
	d.h.pollEnds("kid", c)
	offline, _ := d.waitTimer(t, n1, 10*time.Second)
	d.clock.add(2 * time.Minute)
	d.ft.fire(offline)
	run, _ := d.waitTimer(t, qi+1, dotfilesRunTimeout(OpDotfilesPull))
	n2 := d.timerCount()
	d.ft.fire(run)
	if r := got(t, ch); !errors.Is(r.err, ErrRelayTimeout) {
		t.Fatalf("relay: %v", r.err)
	}
	after, _ := d.waitTimer(t, n2, 10*time.Second)
	if st, _ := d.h.Status(); !st[0].Online {
		t.Fatal("offline before the grace window after the job")
	}
	d.clock.add(10 * time.Second)
	d.ft.fire(after)
	d.ft.fire(after)
	wantEvents(t, d.n, "kid", "machine.online", "operation.failed", "machine.offline")
	if st, _ := d.h.Status(); st[0].Online {
		t.Fatal("still online")
	}
}

// A job no poll took is no sign of life: a silent machine goes offline once
// OfflineAfter has passed since its last real poll, whatever dotfiles relays
// were withdrawn meanwhile, and the next relay, dotfiles or not, is refused
// as offline (rather than kept online by each withdrawal until the queue is
// full and everything answers busy).
func TestDotfilesUndeliveredJobIsNoSignOfLife(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	c := d.connect()
	n0 := d.timerCount()
	d.h.pollEnds("kid", c) // the last poll: the child goes silent
	offline, _ := d.waitTimer(t, n0, 10*time.Second)

	// Admitted inside the grace window; no poll ever takes it.
	d.clock.add(5 * time.Second)
	ch, queue, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	d.clock.add(dotfilesQueueWait)
	d.ft.fire(offline) // the window ended during the queue wait: skipped while the job is in hand
	wantEvents(t, d.n, "kid", "machine.online")
	n1 := d.timerCount()
	d.ft.fire(queue)
	if r := got(t, ch); !errors.Is(r.err, ErrNotDelivered) {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	if st, err := d.h.Status(); err != nil || len(st) != 1 || st[0].Online {
		t.Fatalf("status after a job no poll took: %+v %v", st, err)
	}
	// The window from the last poll is over, so the check runs at once.
	atOnce, _ := d.waitTimer(t, n1, 0)
	d.ft.fire(atOnce)
	wantEvents(t, d.n, "kid", "machine.online", "machine.offline")
	for _, j := range []Job{dfJob(OpDotfilesStatus), {Op: OpList}} {
		if _, err := d.h.Relay(context.Background(), "kid", j); !errors.Is(err, ErrAgentOffline) {
			t.Fatalf("%s after the window: %v, want ErrAgentOffline", j.Op, err)
		}
	}
	if n := len(d.conn(t).queue); n != 1 {
		t.Fatalf("queue %d, want only the withdrawn job", n)
	}

	// Withdrawn inside the window (the caller left 2 s after the last poll
	// ended): online until the window from that poll ends, and the offline
	// check runs then, not a whole window after the withdrawal.
	d = newDotfilesHub(t, dfOpts{mirror: true})
	c = d.connect()
	d.h.pollEnds("kid", c)
	d.clock.add(2 * time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	ch, _, _ = d.queued(t, ctx, dfJob(OpDotfilesPlan))
	n2 := d.timerCount()
	cancel()
	if r := got(t, ch); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("cancelled relay: %v", r.err)
	}
	left, _ := d.waitTimer(t, n2, 8*time.Second)
	if st, _ := d.h.Status(); !st[0].Online {
		t.Fatal("offline inside the window from the last poll")
	}
	d.clock.add(8 * time.Second)
	if st, _ := d.h.Status(); st[0].Online {
		t.Fatal("online after the window from the last poll")
	}
	d.ft.fire(left)
	wantEvents(t, d.n, "kid", "machine.online", "machine.offline")
}

// A machine forgotten during a job (its name enrolled again) arms nothing
// when the job ends.
func TestDotfilesJobEndsOnForgottenMachine(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	c := d.connect()
	ch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	pj := d.take(t)
	d.h.pollEnds("kid", c)
	d.h.forgetMachine("kid")
	n1 := d.timerCount()
	if code := d.answer(pj.job.ID, goodAnswer(OpDotfilesStatus)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	got(t, ch)
	if armed := d.armedSince(n1); len(armed) != 0 {
		t.Fatalf("timers armed for a forgotten machine: %v", armed)
	}
	wantEvents(t, d.n, "kid", "machine.online", "machine.offline")
}

// --- answers through the hub ------------------------------------------------------------

// A valid answer reaches the relay as the hub accepted it, the child's error
// text replaced by the hub's fixed text; the hub log carries the summary
// only.
func TestDotfilesAnswerThroughHub(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	ans := goodAnswer(OpDotfilesLink)
	ans.Error = dfSentinel // ignored on an OK answer
	r := d.roundTrip(t, dfJob(OpDotfilesLink), ans)
	if r.err != nil || !r.res.OK || r.res.Error != "" || r.res.Dotfiles == nil || len(r.res.Dotfiles.Entries) != 2 {
		t.Fatalf("link: %+v %v", r.res, r.err)
	}
	logs := d.logs.String()
	if !strings.Contains(logs, "agent=kid op=dotfiles.link ok=true code=- plan="+testPlanID[:12]+" mode=link entries=2 changed=1 failed=0") {
		t.Fatalf("log line:\n%s", logs)
	}
	for _, s := range []string{testPlanID, "bash/.bashrc", "~/.bashrc", bakName} {
		if strings.Contains(logs, s) {
			t.Fatalf("the hub log holds %q:\n%s", s, logs)
		}
	}

	r = d.roundTrip(t, dfJob(OpDotfilesStatus), Result{Code: CodeLocked, Error: dfSentinel})
	if r.err != nil || r.res.OK || r.res.Code != CodeLocked || r.res.Error != DotfilesErrorText(CodeLocked) || r.res.Dotfiles != nil {
		t.Fatalf("locked: %+v %v", r.res, r.err)
	}
	failed := d.n.of("operation.failed", "kid")
	if len(failed) != 1 || !sameFields(failed[0].fields, map[string]string{"machine": "kid", "op": OpDotfilesStatus, "error": DotfilesErrorText(CodeLocked)}) {
		t.Fatalf("operation.failed: %+v", failed)
	}
	d.noChildText(t, dfSentinel, "hunter2")
}

// A hostile answer becomes invalid_answer with the hub's text: nothing the
// child sent (paths, text, other blocks) reaches the relay, an event or the
// hub log, and an invalid not_granted does not touch the mirror.
func TestDotfilesHostileAnswerThroughHub(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	hostile := []any{
		func() Result {
			r := goodAnswer(OpDotfilesStatus)
			r.Dotfiles.Entries[0].Target = "/home/alice/.ssh/id_ed25519"
			r.Error = dfSentinel
			return r
		}(),
		Result{OK: true, Value: dfSentinel, Dotfiles: &DotfilesResult{Registered: true}},
		Result{Code: CodeInvalidAnswer, Error: dfSentinel},
		Result{Code: CodeNotGranted, Error: dfSentinel, Dotfiles: &DotfilesResult{Registered: true}},
		Result{OK: true, Profile: &profile.Profile{Name: "dev", Secrets: map[string]profile.SecretRef{"K": testRef}}},
		json.RawMessage(`{"ok":true,"dotfiles":{"registered":true,"repo":{"git":true,"branch":"main","head":"` + hexA + `","upstream":"https://user:hunter2@example.invalid/repo.git","ahead":0,"behind":0,"dirty":0}}}`),
	}
	for i, body := range hostile {
		r := d.roundTrip(t, dfJob(OpDotfilesStatus), body)
		if r.err != nil || r.res.OK || r.res.Code != CodeInvalidAnswer || r.res.Error != DotfilesErrorText(CodeInvalidAnswer) ||
			r.res.Dotfiles != nil || r.res.Value != "" || r.res.Profile != nil {
			t.Fatalf("hostile answer %d: %+v %v", i, r.res, r.err)
		}
	}
	for _, ev := range d.n.of("operation.failed", "kid") {
		if ev.fields["error"] != DotfilesErrorText(CodeInvalidAnswer) {
			t.Fatalf("operation.failed: %+v", ev)
		}
	}
	if !HasCap(d.agentCaps(t), CapDotfiles) {
		t.Fatal("an invalid not_granted answer dropped the mirror")
	}
	if !strings.Contains(d.logs.String(), "invalid dotfiles answer") {
		t.Fatalf("no log line for the refusal:\n%s", d.logs.String())
	}
	d.noChildText(t, dfSentinel, "hunter2", "/home/alice", "example.invalid")
}

// An older child answers "unknown operation": the relay gets
// unknown_operation with the update text.
func TestDotfilesOlderChild(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	r := d.roundTrip(t, dfJob(OpDotfilesStatus), json.RawMessage(`{"ok":false,"error":"unknown operation \"dotfiles.status\""}`))
	if r.err != nil || r.res.Code != CodeUnknownOperation || r.res.Error != DotfilesErrorText(CodeUnknownOperation) || r.res.Dotfiles != nil {
		t.Fatalf("older child: %+v %v", r.res, r.err)
	}
}

// --- events -------------------------------------------------------------------------------

// dotfiles.changed {machine, op} fires only when something changed (decision
// 25), a stopped run that changed entries included; operation.failed carries
// the fixed text; no dotfiles answer fires hosts.changed or profile.changed.
func TestDotfilesEvents(t *testing.T) {
	stoppedCopy := &DotfilesResult{Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{{Src: "a", Target: "~/a", Op: "linked"}}}
	stoppedNone := &DotfilesResult{Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{{Src: "a", Target: "~/a", Op: "ok"}}}
	newPlan := &DotfilesResult{Mode: DotfilesModeLink, PlanID: otherPlanID, Entries: []DotfilesEntry{{Src: "a", State: "missing", Op: "would-linked"}}}
	noopPull := goodAnswer(OpDotfilesPull)
	noopPull.Dotfiles.Pulled.To = hexA
	nothingLinked := goodAnswer(OpDotfilesLink)
	nothingLinked.Dotfiles.Entries[0].Op = "ok"
	dryUnlink := &DotfilesResult{Recorded: 1, Entries: []DotfilesEntry{{Target: "~/a", Op: "unlinked"}}}
	keptOnly := &DotfilesResult{Recorded: 1, Entries: []DotfilesEntry{{Target: "~/a", Op: "kept", Reason: "copy_kept"}}}
	dry := Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}
	for _, c := range []struct {
		name    string
		job     Job
		res     Result
		failed  string // the code whose text operation.failed carries; "" for none
		changed bool
	}{
		{"status", dfJob(OpDotfilesStatus), goodAnswer(OpDotfilesStatus), "", false},
		{"plan", dfJob(OpDotfilesPlan), goodAnswer(OpDotfilesPlan), "", false},
		{"pull moved", dfJob(OpDotfilesPull), goodAnswer(OpDotfilesPull), "", true},
		{"pull up to date", dfJob(OpDotfilesPull), noopPull, "", false},
		{"pull ran, state unread", dfJob(OpDotfilesPull), Result{Code: CodeStopped, Dotfiles: &DotfilesResult{Registered: true}}, CodeStopped, true},
		{"pull stopped before git", dfJob(OpDotfilesPull), Result{Code: CodeStopped}, CodeStopped, false},
		{"link changed", dfJob(OpDotfilesLink), goodAnswer(OpDotfilesLink), "", true},
		{"link nothing to do", dfJob(OpDotfilesLink), nothingLinked, "", false},
		{"link stopped after a change", dfJob(OpDotfilesLink), Result{Code: CodeStopped, Dotfiles: stoppedCopy}, CodeStopped, true},
		{"link stopped before a change", dfJob(OpDotfilesLink), Result{Code: CodeStopped, Dotfiles: stoppedNone}, CodeStopped, false},
		{"link plan changed", dfJob(OpDotfilesLink), Result{Code: CodePlanChanged, Dotfiles: newPlan}, CodePlanChanged, false},
		{"unlink restored", dfJob(OpDotfilesUnlink), goodAnswer(OpDotfilesUnlink), "", true},
		{"unlink kept only", dfJob(OpDotfilesUnlink), Result{OK: true, Dotfiles: keptOnly}, "", false},
		{"unlink dry run", dry, Result{OK: true, Dotfiles: dryUnlink}, "", false},
		{"status refused", dfJob(OpDotfilesStatus), Result{Code: CodeReadOnly, Error: dfSentinel}, CodeReadOnly, false},
		{"pull refused", dfJob(OpDotfilesPull), Result{Code: CodeRepoDirty, Error: dfSentinel}, CodeRepoDirty, false},
		{"invalid answer", dfJob(OpDotfilesLink), Result{OK: true}, CodeInvalidAnswer, false},
	} {
		n := &captureNotifier{}
		h, err := NewHub(HubConfig{State: NewHubState(t.TempDir()), Notifier: n})
		if err != nil {
			t.Fatal(err)
		}
		res, _ := checkDotfilesAnswer(c.job, c.res)
		h.mu.Lock()
		h.emitResultLocked("kid", c.job, res)
		h.mu.Unlock()
		var want []capturedEvent
		if c.failed != "" {
			want = append(want, capturedEvent{"operation.failed", map[string]string{"machine": "kid", "op": c.job.Op, "error": DotfilesErrorText(c.failed)}})
		}
		if c.changed {
			want = append(want, capturedEvent{"dotfiles.changed", map[string]string{"machine": "kid", "op": c.job.Op}})
		}
		all := n.all()
		if len(all) != len(want) {
			t.Fatalf("%s: events %+v, want %+v", c.name, all, want)
		}
		for i := range want {
			if all[i].event != want[i].event || !sameFields(all[i].fields, want[i].fields) {
				t.Fatalf("%s: event %d %+v, want %+v", c.name, i, all[i], want[i])
			}
		}
		assertNamesOnly(t, n, dfSentinel)
	}
}

// --- the mirror: /v1/agent/caps, SetLocalCap, the drop on not_granted ----------------------

func TestAgentCapsRoute(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	ip := "192.0.2.10"
	countOf := func(caps []string, c string) int {
		n := 0
		for _, x := range caps {
			if x == c {
				n++
			}
		}
		return n
	}
	for i, step := range []struct {
		body string
		want bool
	}{
		{`{"cap":"dotfiles","allowed":true}`, true},
		{`{"cap":"dotfiles","allowed":true}`, true}, // already held
		{`{"cap":"dotfiles","allowed":false}`, false},
		{`{"cap":"dotfiles","allowed":false}`, false}, // already absent
		{`{"allowed":true,"cap":"dotfiles"}`, true},
	} {
		if code := d.caps(d.cred, ip, step.body); code != http.StatusNoContent {
			t.Fatalf("step %d: HTTP %d", i, code)
		}
		caps := d.agentCaps(t)
		if got := countOf(caps, CapDotfiles); got != map[bool]int{true: 1, false: 0}[step.want] || !HasCap(caps, CapInventory) {
			t.Fatalf("step %d: caps %v", i, caps)
		}
	}
	before := d.agentCaps(t)
	for _, body := range []string{
		`{"cap":"hosts","allowed":true}`,
		`{"cap":"inventory","allowed":false}`,
		`{"cap":"printers","allowed":true}`, // not a capability at all (packages is a local cap since phase F)
		`{"cap":"","allowed":true}`,
		`{"cap":"DOTFILES","allowed":true}`,
		`{"cap":"dotfiles"}`,
		`{"cap":"dotfiles","allowed":null}`,
		`{"cap":"dotfiles","allowed":"yes"}`,
		`{"cap":"dotfiles","allowed":false,"path":"/etc"}`,
		`{"cap":"dotfiles","allowed":false}{}`,
		`not json`,
		``,
	} {
		if code := d.caps(d.cred, ip, body); code != http.StatusBadRequest {
			t.Fatalf("%s: HTTP %d, want 400", body, code)
		}
	}
	if after := d.agentCaps(t); !slices.Equal(before, after) {
		t.Fatalf("a refused request changed the caps: %v -> %v", before, after)
	}
	// The admin listener does not serve the route.
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/caps", strings.NewReader(`{"cap":"dotfiles","allowed":true}`))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("Authorization", "Bearer admin-token")
	rr := httptest.NewRecorder()
	d.h.AdminHandler("admin-token").ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("admin listener: HTTP %d", rr.Code)
	}
	// No credential, or a wrong one: 401.
	if code := d.caps("", "192.0.2.11", `{"cap":"dotfiles","allowed":true}`); code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d", code)
	}
	if code := d.caps(strings.Repeat("b", 64), "192.0.2.12", `{"cap":"dotfiles","allowed":true}`); code != http.StatusUnauthorized {
		t.Fatalf("unknown credential: %d", code)
	}
	// The agents file cannot be read: 503, never 401 (the child would stop).
	path := filepath.Join(d.st.Dir(), agentsFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	if code := d.caps(d.cred, ip, `{"cap":"dotfiles","allowed":true}`); code != http.StatusServiceUnavailable {
		t.Fatalf("unreadable state: %d", code)
	}
	if err := writeFileAtomic(path, good); err != nil {
		t.Fatal(err)
	}
	// Revoked: 401.
	if err := d.st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	if code := d.caps(d.cred, "192.0.2.13", `{"cap":"dotfiles","allowed":true}`); code != http.StatusUnauthorized {
		t.Fatalf("revoked: %d", code)
	}
	if got := d.n.all(); len(got) != 0 {
		t.Fatalf("the caps route fired events: %+v", got)
	}
}

// The handler re-checks the enrollment under the state lock: a machine
// revoked and enrolled again under its name since its request was
// authenticated gets 401, and nothing changes.
func TestAgentCapsRaceWithReEnrollment(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	stale := d.rec
	if err := d.st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	secret, _, err := d.st.CreateInvite("kid", RoleReadWrite, time.Hour, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.st.Enroll(secret, ""); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(d.st.Dir(), agentsFile))
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/caps", strings.NewReader(`{"cap":"dotfiles","allowed":true}`))
	rr := httptest.NewRecorder()
	d.h.agentCaps(rr, req, stale)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("stale enrollment: HTTP %d", rr.Code)
	}
	after, _ := os.ReadFile(filepath.Join(d.st.Dir(), agentsFile))
	if !bytes.Equal(before, after) {
		t.Fatal("agents.json changed for a stale enrollment")
	}
}

func TestSetLocalCap(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{caps: []string{CapHosts, CapInventory}})
	path := filepath.Join(d.st.Dir(), agentsFile)
	read := func() []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	start := read()
	for _, c := range []string{CapHosts, CapInventory, "", "printers"} {
		for _, allowed := range []bool{true, false} {
			if err := d.st.SetLocalCap(d.rec, c, allowed); !errors.Is(err, errNotLocalCap) {
				t.Fatalf("SetLocalCap(%q, %v): %v", c, allowed, err)
			}
		}
	}
	if !bytes.Equal(start, read()) {
		t.Fatal("a refused cap changed agents.json")
	}
	if err := d.st.SetLocalCap(d.rec, CapDotfiles, false); err != nil { // absent: nothing to do
		t.Fatal(err)
	}
	if !bytes.Equal(start, read()) {
		t.Fatal("removing an absent cap rewrote agents.json")
	}
	if err := d.st.SetLocalCap(d.rec, CapDotfiles, true); err != nil {
		t.Fatal(err)
	}
	held := read()
	if err := d.st.SetLocalCap(d.rec, CapDotfiles, true); err != nil || !bytes.Equal(held, read()) {
		t.Fatalf("adding a held cap: %v", err)
	}
	if caps := d.agentCaps(t); !slices.Equal(caps, []string{CapHosts, CapInventory, CapDotfiles}) {
		t.Fatalf("caps %v", caps)
	}
	if err := d.st.SetLocalCap(d.rec, CapDotfiles, false); err != nil {
		t.Fatal(err)
	}
	if caps := d.agentCaps(t); !slices.Equal(caps, []string{CapHosts, CapInventory}) {
		t.Fatalf("caps after removal %v", caps)
	}

	// Another machine's record is never touched; a stale or unknown
	// enrollment is unauthorized.
	other := d.rec
	other.Name = "other"
	if err := d.st.SetLocalCap(other, CapDotfiles, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unknown machine: %v", err)
	}
	wrongCred := d.rec
	wrongCred.CredentialHash = HashSecret(strings.Repeat("c", 64))
	if err := d.st.SetLocalCap(wrongCred, CapDotfiles, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("other credential: %v", err)
	}
	if err := d.st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	if err := d.st.SetLocalCap(d.rec, CapDotfiles, false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked: %v", err)
	}
}

// A not_granted answer drops the hub's mirror, so the next relay is refused
// at once. The drop waits for the state lock outside h.mu: while it waits
// the hub keeps serving, and the relay gets the answer only after it. The
// mirror here was hand-edited into agents.json (no supported path writes
// it from the hub side).
func TestNotGrantedAnswerDropsMirror(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	agents, err := d.st.readAgents()
	if err != nil {
		t.Fatal(err)
	}
	agents[0].Caps = append(agents[0].Caps, CapDotfiles)
	if err := d.st.writeAgents(agents); err != nil {
		t.Fatal(err)
	}
	d.connect()
	ch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	pj := d.take(t)

	lock := filepath.Join(d.st.Dir(), lockFile)
	if err := os.WriteFile(lock, nil, 0o600); err != nil { // another parent command holds the state
		t.Fatal(err)
	}
	answered := make(chan int, 1)
	go func() { answered <- d.answer(pj.job.ID, Result{Code: CodeNotGranted, Error: dfSentinel}) }()
	d.n.waitCount(t, "operation.failed", "kid", 1) // emitted under h.mu, before the drop
	served := make(chan struct{})
	go func() {
		_, _ = d.h.Status()
		close(served)
	}()
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("the hub stopped serving while the mirror drop waits for the state lock")
	}
	d.busyNow(t, Job{Op: OpList}) // takes h.mu; the job is not over yet
	stillWaiting(t, ch)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	r := got(t, ch)
	if r.err != nil || r.res.Code != CodeNotGranted || r.res.Error != DotfilesErrorText(CodeNotGranted) {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	if code := <-answered; code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	if caps := d.agentCaps(t); HasCap(caps, CapDotfiles) || !HasCap(caps, CapInventory) {
		t.Fatalf("caps after not_granted: %v", caps)
	}
	if _, err := d.h.Relay(context.Background(), "kid", dfJob(OpDotfilesStatus)); !errors.Is(err, ErrAgentNoDotfiles) {
		t.Fatalf("relay after the drop: %v", err)
	}
	if !strings.Contains(d.logs.String(), "the dotfiles mirror is dropped") {
		t.Fatalf("log:\n%s", d.logs.String())
	}
	d.noChildText(t, dfSentinel)
}

// A not_granted answer to a hosts job leaves the dotfiles mirror alone.
func TestHostsNotGrantedKeepsDotfilesMirror(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true, caps: []string{CapHosts, CapInventory}})
	d.connect()
	ch := d.relay(context.Background(), Job{Op: OpHostsList})
	pj := d.take(t)
	if code := d.answer(pj.job.ID, Result{Code: CodeNotGranted, Error: "hosts editing was not granted"}); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	if r := got(t, ch); r.err != nil || r.res.Code != CodeNotGranted {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	if !HasCap(d.agentCaps(t), CapDotfiles) {
		t.Fatal("a hosts refusal dropped the dotfiles mirror")
	}
}

// --- end to end over the real listeners -------------------------------------------------------

// The real poll path: a child announces its allowance over pinned TLS, the
// hub relays a status and a pull to it (the poll hands them over, the
// answers are checked), the loopback admin client is refused, and the
// announcement of the denial makes the hub refuse at once.
func TestDotfilesEndToEnd(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n })
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	announce := func(allowed bool) {
		t.Helper()
		body := map[string]any{"cap": CapDotfiles, "allowed": allowed}
		if _, err := doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/caps", c.binding.Credential, body, nil); err != nil {
			t.Fatalf("announce %v: %v", allowed, err)
		}
	}
	announce(true)
	hostileChild(t, e, c, func(j Job) Result {
		if j.IsDotfiles() {
			return goodAnswer(j.Op)
		}
		return Result{OK: true, Profiles: []string{}}
	})
	if res, err := e.rh.Hub.Relay(context.Background(), "kid", dfJob(OpDotfilesStatus)); err != nil || !res.OK || res.Dotfiles == nil || res.Dotfiles.Repo.Head != hexA {
		t.Fatalf("status: %+v %v", res, err)
	}
	if res, err := e.rh.Hub.Relay(context.Background(), "kid", dfJob(OpDotfilesPull)); err != nil || !res.OK {
		t.Fatalf("pull: %+v %v", res, err)
	}
	if got := n.of("dotfiles.changed", "kid"); len(got) != 1 || !sameFields(got[0].fields, map[string]string{"machine": "kid", "op": OpDotfilesPull}) {
		t.Fatalf("dotfiles.changed: %+v", got)
	}
	if _, err := e.admin.Relay("kid", dfJob(OpDotfilesStatus)); err == nil || !strings.Contains(err.Error(), "only available from the panel") {
		t.Fatalf("admin client: %v", err)
	}
	announce(false)
	if _, err := e.rh.Hub.Relay(context.Background(), "kid", dfJob(OpDotfilesStatus)); !errors.Is(err, ErrAgentNoDotfiles) {
		t.Fatalf("after deny: %v", err)
	}
	// The other relays still work.
	if res, err := e.rh.Hub.Relay(context.Background(), "kid", Job{Op: OpList}); err != nil || !res.OK {
		t.Fatalf("list: %+v %v", res, err)
	}
}
