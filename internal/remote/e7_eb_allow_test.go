package remote

// Gate E7, package eb: a dotfiles job that reads parent.json while `envmgr
// agent allow` is between the parent's 204 and its write. The parent sets
// its mirror before it answers the announce and relays dotfiles jobs from
// then on; a job that read "no allowance" then answered not_granted, the
// parent dropped its mirror, and the next reconcile removed the allowance
// the allow wrote a moment later. The allow now holds the allow lock from
// before its announce until its write, and such a job waits for it.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// allowWorld is an agent of h on w's machine whose binding folder (returned)
// holds no allowance yet.
func allowWorld(t *testing.T, h *fakeHub, w dotWorld) (*Agent, string) {
	t.Helper()
	b := h.binding()
	dir := bound(t, b)
	a, err := NewAgent(b, &profile.Store{Dir: w.envmgr}, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.BindingDir, a.HostsFile = &svc, false, dir, tempHosts(t)
	return a, dir
}

// statusAsync runs a status job on a in the background.
func statusAsync(a *Agent) <-chan Result {
	out := make(chan Result, 1)
	tg := a.target()
	go func() { out <- ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesStatus}) }()
	return out
}

// holdAllowLock takes the allow lock of dir as an allow under way holds it.
func holdAllowLock(t *testing.T, dir string) func() {
	t.Helper()
	unlock, err := filelock.TryLock(filepath.Join(dir, allowLockFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	return unlock
}

// A job that finds no allowance while an allow holds the allow lock waits
// for that allow: what it wrote counts. An allow that ends without writing
// (its write failed after the parent's 204) leaves the job not granted.
func TestJobWaitsForAnAllowUnderWay(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := allowWorld(t, h, w)

	release := holdAllowLock(t, dir)
	job := statusAsync(a)
	select {
	case res := <-job:
		t.Fatalf("the job did not wait for the allow under way: %+v", res)
	case <-time.After(300 * time.Millisecond):
	}
	writeAllowance(t, dir, CapDotfiles, time.Now())
	release()
	if res := <-job; !res.OK || res.Dotfiles == nil {
		t.Fatalf("status once the allow wrote: %+v", res)
	}

	b := loadBound(t, dir)
	b.dropAllowance(CapDotfiles, nil)
	if err := SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	release = holdAllowLock(t, dir)
	job = statusAsync(a)
	time.Sleep(100 * time.Millisecond)
	release()
	if res := <-job; res.OK || res.Code != CodeNotGranted || res.Dotfiles != nil {
		t.Fatalf("status after an allow that wrote nothing: %+v", res)
	}
}

// An allow that still holds the allow lock after allowSettleWait: the job is
// answered locked (the parent keeps its mirror; the job can be tried again),
// never not_granted, and this machine's log says why.
func TestJobAnswersLockedWhileAnAllowStaysUnderWay(t *testing.T) {
	prev := allowSettleWait
	allowSettleWait = 200 * time.Millisecond
	t.Cleanup(func() { allowSettleWait = prev })
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := allowWorld(t, h, w)
	buf := &syncBuf{}
	a.log = log.New(buf, "", 0)
	holdAllowLock(t, dir)
	h.set(func(h *fakeHub) { h.jobs = []string{`{"id":"%ID%","op":"dotfiles.status"}`} })
	start := time.Now()
	if err := a.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	h.mu.Lock()
	answer := string(h.results[0])
	h.mu.Unlock()
	logged := buf.String()
	if strings.Contains(answer, a.b.Credential) || strings.Contains(logged, a.b.Credential) {
		t.Fatal("the answer or the agent log holds the credential")
	}
	var res Result
	if err := json.Unmarshal([]byte(answer), &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Code != CodeLocked || res.Error != dotfilesTexts[CodeLocked] || res.Dotfiles != nil {
		t.Fatalf("a job while an allow stays under way: %s", answer)
	}
	if took < allowSettleWait || took > 3*time.Second {
		t.Fatalf("answered after %v", took)
	}
	if !strings.Contains(logged, "answered locked") || !strings.Contains(logged, "did not finish") {
		t.Fatalf("agent log: %q", logged)
	}
}

// Without an allow under way nothing is waited for: no allow ever ran here
// (no lock file, and the read makes none), or the lock is free.
func TestNoAllowUnderWayNoWait(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := allowWorld(t, h, w)
	lock := filepath.Join(dir, allowLockFile)
	for _, stage := range []string{"no lock file", "a free lock"} {
		start := time.Now()
		res := <-statusAsync(a)
		if res.Code != CodeNotGranted || time.Since(start) > allowSettleWait/2 {
			t.Fatalf("%s: %+v after %v", stage, res, time.Since(start))
		}
		if _, err := os.Lstat(lock); stage == "no lock file" && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the read made the allow lock file: %v", err)
		}
		holdAllowLock(t, dir)() // an allow ran once and ended
	}
}

// End to end with the real allow: a job the parent relays while it answers
// the announce (its mirror is set) reads parent.json before the allowance is
// written and runs once it is; the allow lock is held across the announce,
// the binding lock is not (TestAllowDenyLockBusy).
func TestJobDuringAllowRunsAfterTheWrite(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, dir := allowWorld(t, h, w)
	var job <-chan Result
	held := false
	h.set(func(h *fakeHub) {
		h.onAnnounce = func() {
			unlock, err := filelock.TryLock(filepath.Join(dir, allowLockFile))
			if err == nil {
				unlock()
			}
			held = errors.Is(err, filelock.ErrBusy)
			job = statusAsync(a)
			time.Sleep(150 * time.Millisecond) // the job reads parent.json before the 204
		}
	})
	if _, err := AllowLocalCap(context.Background(), dir, a.b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	var got <-chan Result
	var sawHeld bool
	h.set(func(h *fakeHub) { got, sawHeld, h.onAnnounce = job, held, nil })
	if !sawHeld {
		t.Fatal("the allow lock was not held across the announce")
	}
	if res := <-got; !res.OK || res.Dotfiles == nil {
		t.Fatalf("a job relayed while the allow was under way: %+v", res)
	}
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("the allowance was not written")
	}
}
