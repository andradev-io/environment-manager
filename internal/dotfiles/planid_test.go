package dotfiles

// Phase E, section 4 of the design note and section 11 group 6: the plan id
// is deterministic, changes with every input it covers (and not with what it
// leaves out), and Link with ExpectPlan applies only that plan.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const twoLinks = `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "keys", "dest": "~/k1"}`

// planWorld is a world with twoLinks registered and a file of the user's in
// the way at ~/.zshrc.
func planWorld(t *testing.T) (world, Service) {
	t.Helper()
	w := newWorld(t)
	s := w.svc(t, twoLinks)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	return w, s
}

// planIDOf is the plan id of a dry run in copy or link mode.
func planIDOf(t *testing.T, s Service, copyMode bool) string {
	t.Helper()
	res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: copyMode, WantPlanID: true})
	if err != nil || !ValidPlanID(res.PlanID) {
		t.Fatalf("plan id: %q %v", res.PlanID, err)
	}
	return res.PlanID
}

func TestPlanIDDeterministic(t *testing.T) {
	w, s := planWorld(t)
	id := planIDOf(t, s, true)
	again := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	if got := planIDOf(t, again, true); got != id {
		t.Fatalf("another Service: %s, want %s", got, id)
	}
	if got := planIDOf(t, s, true); got != id {
		t.Fatalf("a second dry run: %s, want %s", got, id)
	}

	// another process
	cmd := exec.Command(os.Args[0], "-test.run=^TestPlanIDHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "ENVMGR_TEST_PLANID_STORE="+w.envmgr, "ENVMGR_TEST_PLANID_HOME="+w.home, "ENVMGR_TEST_PLANID_REALHOME="+w.realHome)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helper: %v\n%s", err, out)
	}
	var got string
	for sc := bufio.NewScanner(bytes.NewReader(out)); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "plan id: "); ok {
			got = v
		}
	}
	if got != id {
		t.Fatalf("another process: %q, want %s\n%s", got, id, out)
	}
}

// TestPlanIDHelperProcess is not a test: TestPlanIDDeterministic runs it in
// a new process to compute the plan id of its world there.
func TestPlanIDHelperProcess(t *testing.T) {
	store := os.Getenv("ENVMGR_TEST_PLANID_STORE")
	if store == "" {
		t.Skip("helper process only")
	}
	real := os.Getenv("ENVMGR_TEST_PLANID_REALHOME")
	s := Service{Store: Store{Dir: store}, Home: os.Getenv("ENVMGR_TEST_PLANID_HOME"), RealHome: real, Env: func(k string) string {
		if k == "HOME" || k == "USERPROFILE" {
			return real
		}
		return ""
	}}
	res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true, WantPlanID: true})
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("plan id: " + res.PlanID + "\n")
}

// Every input changes the id; what it leaves out does not.
func TestPlanIDChanges(t *testing.T) {
	type change struct {
		name     string
		copyMode bool
		apply    func(t *testing.T, w world, s Service)
		same     bool // a change the id must not see
	}
	at := func(w world, p string) string { return filepath.Join(w.home, p) }
	record := func(t *testing.T, s Service, links ...AppliedLink) {
		t.Helper()
		if err := s.Store.SaveApplied(Applied{Links: links}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []change{
		{name: "manifest bytes", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			write(t, filepath.Join(w.repo, ManifestFile), `{"links": [`+twoLinks+`]} `)
		}},
		{name: "entry state", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			write(t, at(w, "k1"), "now in the way")
		}},
		{name: "mtime of a file in the way", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			when := time.Now().Add(-time.Hour)
			if err := os.Chtimes(at(w, ".zshrc"), when, when); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "size of a file in the way", copyMode: false, apply: func(t *testing.T, w world, s Service) {
			fi, _ := os.Stat(at(w, ".zshrc"))
			write(t, at(w, ".zshrc"), "# mine, longer")
			os.Chtimes(at(w, ".zshrc"), fi.ModTime(), fi.ModTime())
		}},
		{name: "mode", copyMode: true, apply: nil},
		{name: "copy-mode source content", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			write(t, filepath.Join(w.repo, "keys"), "evil kez")
		}},
		{name: "link-mode source content", copyMode: false, same: true, apply: func(t *testing.T, w world, s Service) {
			write(t, filepath.Join(w.repo, "keys"), "evil kez")
		}},
		{name: "an interrupted record", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			record(t, s, AppliedLink{Dest: at(w, "k1"), Intent: &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy"}})
		}},
		{name: "the record's backup", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			record(t, s, AppliedLink{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "copy", Backup: at(w, ".zshrc.envmgr-bak-20260101-000000")})
		}},
		{name: "the record's newer backups", copyMode: true, apply: func(t *testing.T, w world, s Service) {
			record(t, s, AppliedLink{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "copy", Backup: at(w, ".zshrc.envmgr-bak-20250101-000000"), Others: []string{at(w, ".zshrc.envmgr-bak-20260102-000000")}})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, s := planWorld(t)
			if strings.HasPrefix(c.name, "the record's") {
				// the baseline already has a record for the entry
				record(t, s, AppliedLink{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "copy", Backup: at(w, ".zshrc.envmgr-bak-20250101-000000")})
			}
			before := planIDOf(t, s, c.copyMode)
			after := planIDOf(t, s, !c.copyMode)
			if c.apply != nil {
				c.apply(t, w, s)
				after = planIDOf(t, s, c.copyMode)
			}
			if (before == after) != c.same {
				t.Fatalf("before %s after %s (same expected: %v)", before, after, c.same)
			}
		})
	}

	t.Run("HEAD", func(t *testing.T) {
		gitSandbox(t)
		w, s := planWorld(t)
		gitIn(t, w.repo, "init", "-q")
		gitIn(t, w.repo, "add", "-A")
		gitIn(t, w.repo, "commit", "-qm", "one")
		before := planIDOf(t, s, false)
		if got := planIDOf(t, s, false); got != before {
			t.Fatal("not deterministic with git")
		}
		gitIn(t, w.repo, "commit", "-q", "--allow-empty", "-m", "two")
		if after := planIDOf(t, s, false); after == before {
			t.Fatal("a new HEAD gave the same id")
		}
		// the dirty flag is not covered: a changed tracked file in link mode
		write(t, filepath.Join(w.repo, "keys"), "edited")
		head := planIDOf(t, s, false)
		write(t, filepath.Join(w.repo, "keys"), "edited again")
		if planIDOf(t, s, false) != head {
			t.Fatal("a local change in link mode changed the id")
		}
	})

	t.Run("GOOS", func(t *testing.T) {
		w, s := planWorld(t)
		p, err := s.Plan("")
		if err != nil {
			t.Fatal(err)
		}
		dry, id, err := s.dryRunID(context.Background(), p, LinkOptions{Copy: true})
		if err != nil {
			t.Fatal(err)
		}
		other, err := s.planID(context.Background(), p, dry, true, "plan9")
		if err != nil || other == id || !ValidPlanID(other) {
			t.Fatalf("another GOOS: %s %v (id %s)", other, err, id)
		}
		_ = w
	})
}

// Length prefixes: text that moves from one field into the next gives
// another id.
func TestPlanIDLengthPrefix(t *testing.T) {
	base := planIDInput{goos: "linux", mode: "link", repo: "/r", home: "/h", manifest: "m"}
	ids := map[string]planIDInput{}
	add := func(name string, in planIDInput) {
		id := computePlanID(in)
		for other, prev := range ids {
			if computePlanID(prev) == id {
				t.Fatalf("%s and %s give the same id", name, other)
			}
		}
		if !ValidPlanID(id) {
			t.Fatalf("%s: %q", name, id)
		}
		ids[name] = in
	}
	in := base
	in.repo, in.home = "/ab", "/c"
	add("repo /ab home /c", in)
	in.repo, in.home = "/a", "b/c"
	add("repo /a home b/c", in)
	in = base
	in.entries = []planIDEntry{{linkSrc: "ab", linkDest: "c", record: "absent"}}
	add("src ab dest c", in)
	in.entries = []planIDEntry{{linkSrc: "a", linkDest: "bc", record: "absent"}}
	add("src a dest bc", in)
	in.entries = []planIDEntry{{linkSrc: "a", linkOS: []string{"x", "y"}, record: "absent"}}
	add("os x,y", in)
	in.entries = []planIDEntry{{linkSrc: "a", linkOS: []string{"xy"}, record: "absent"}}
	add("os xy", in)
	in.entries = []planIDEntry{{linkSrc: "a", record: "absent"}, {record: "absent"}}
	add("two entries", in)
	in.entries = []planIDEntry{{linkSrc: "a", record: "absent", backsUp: true}}
	add("backs up", in)
	in.entries = []planIDEntry{{linkSrc: "a", record: "absent"}}
	add("one entry", in)
	if computePlanID(in) != computePlanID(in) {
		t.Fatal("not deterministic")
	}
}

func readRecord(t *testing.T, s Service) []byte {
	t.Helper()
	b, err := os.ReadFile(s.Store.appliedPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A stale id is refused with the new plan and its id, and nothing is
// written: the home, the repository and the record stay byte for byte.
func TestLinkExpectPlanMismatchWritesNothing(t *testing.T) {
	w, s := planWorld(t)
	// a record that exists already
	if res, err := s.Link(context.Background(), LinkOptions{Copy: true, Only: func(it Item) bool { return it.State == StateMissing }}); err != nil || res.Failed() != 0 {
		t.Fatalf("first link: %v %+v", err, res.Actions)
	}
	write(t, filepath.Join(w.repo, "extra"), "x")
	write(t, filepath.Join(w.repo, ManifestFile), `{"links": [`+twoLinks+`, {"src": "extra", "dest": "~/extra"}]}`)
	stale := planIDOf(t, s, true)
	when := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(w.home, ".zshrc"), when, when); err != nil {
		t.Fatal(err)
	}
	fresh := planIDOf(t, s, true)

	home, repo, rec := snapshot(t, w.home), snapshot(t, w.repo), readRecord(t, s)
	res, err := s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: stale})
	if !errors.Is(err, ErrPlanChanged) || err.Error() != "the plan changed; review the new plan" {
		t.Fatalf("stale id: %v", err)
	}
	if res.PlanID != fresh || len(res.Plan.Items) != 3 || len(res.Actions) != 3 {
		t.Fatalf("result: id %s (fresh %s), %d items, %d actions", res.PlanID, fresh, len(res.Plan.Items), len(res.Actions))
	}
	for _, a := range res.Actions {
		if a.Op != "ok" && !strings.HasPrefix(a.Op, "would-") {
			t.Fatalf("not a dry-run action: %+v", a)
		}
	}
	sameSnapshot(t, "home", home, snapshot(t, w.home))
	sameSnapshot(t, "repository", repo, snapshot(t, w.repo))
	if !bytes.Equal(rec, readRecord(t, s)) {
		t.Fatalf("the record changed:\n%s\n%s", rec, readRecord(t, s))
	}

	// the new id applies
	res, err = s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: fresh})
	if err != nil || res.Failed() != 0 || res.PlanID != fresh {
		t.Fatalf("fresh id: %v %+v", err, res.Actions)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, "extra")); string(b) != "x" {
		t.Fatalf("not applied: %q", b)
	}
}

// The id shown applies; run again it is refused (the entries and their
// records changed); a local unlink that restores everything gives the first
// id again (A-B-A, documented: the id only refuses a stale plan).
func TestLinkExpectPlanAppliesOnceAndABA(t *testing.T) {
	w, s := planWorld(t)
	id := planIDOf(t, s, true)
	res, err := s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: id})
	if err != nil || res.Failed() != 0 || res.PlanID != id || res.Actions[0].Op != "copied" || res.Actions[0].Backup == "" {
		t.Fatalf("link: %v %+v", err, res.Actions)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, "k1")); string(b) != "evil key" {
		t.Fatalf("k1 = %q", b)
	}
	after := snapshot(t, w.home)
	if _, err := s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: id}); !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("replay: %v", err)
	}
	sameSnapshot(t, "home after the replay", after, snapshot(t, w.home))

	if u, err := s.Unlink(context.Background(), UnlinkOptions{Force: true}); err != nil || u.Failed() != 0 {
		t.Fatalf("unlink: %v %+v", err, u)
	}
	if got := planIDOf(t, s, true); got != id {
		t.Fatalf("after the unlink: %s, want the first id %s", got, id)
	}
}

// Under a held lock (another envmgr linking) ExpectPlan is refused before
// the plan; nothing is written.
func TestLinkExpectPlanLocked(t *testing.T) {
	w, s := planWorld(t)
	id := planIDOf(t, s, true)
	unlock, err := s.Store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	home := snapshot(t, w.home)
	if _, err := s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: id}); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked: %v", err)
	}
	sameSnapshot(t, "home", home, snapshot(t, w.home))
}

// A change between the compare and the write: an entry that changed is not
// written (changed_since_checked) and what was put there stays; a file in
// the way that was edited is moved aside whole (the backup holds the edit).
func TestLinkExpectPlanChangeAfterCompare(t *testing.T) {
	w, s := planWorld(t)
	id := planIDOf(t, s, true)
	calls := 0
	s.Now = func() time.Time { // called right before each entry is written, in the dry pass and the real one
		calls++
		if calls == 3 { // the first entry of the real pass, after the compare
			write(t, filepath.Join(w.home, ".zshrc"), "# mine, edited")
			write(t, filepath.Join(w.home, "k1"), "put there meanwhile")
		}
		return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	}
	res, err := s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: id})
	if err != nil || len(res.Actions) != 2 {
		t.Fatalf("link: %v %+v", err, res.Actions)
	}
	zsh, k1 := res.Actions[0], res.Actions[1]
	if zsh.Op != "copied" || zsh.Backup == "" {
		t.Fatalf(".zshrc: %+v", zsh)
	}
	if b, _ := os.ReadFile(zsh.Backup); string(b) != "# mine, edited" {
		t.Fatalf("the backup holds %q", b)
	}
	if k1.Err == nil || k1.Reason != ReasonChangedSinceChecked {
		t.Fatalf("k1: %+v", k1)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, "k1")); string(b) != "put there meanwhile" {
		t.Fatalf("k1 holds %q", b)
	}
}

// A dry run with an id and a cancelled context gives no id.
func TestPlanIDNotFromAPartialPass(t *testing.T) {
	_, s := planWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Now = func() time.Time {
		cancel()
		return time.Now()
	}
	res, err := s.Link(ctx, LinkOptions{DryRun: true, Copy: true, WantPlanID: true})
	if !errors.Is(err, context.Canceled) || res.PlanID != "" || len(res.Actions) != 1 {
		t.Fatalf("partial pass: %q %v %+v", res.PlanID, err, res.Actions)
	}
}

// A Link that asks for a plan id in a way that cannot work is refused before
// the lock and before any write: ExpectPlan with DryRun, a plan id with Only
// (an id covers every entry), an ExpectPlan that is not a plan id. (It
// replaces C0's TestLinkPlanIDStubRefuses, whose stub refused every plan
// id.)
func TestLinkPlanIDRefusals(t *testing.T) {
	dir := t.TempDir()
	s := Service{Store: Store{Dir: dir}, Home: t.TempDir(), RealHome: t.TempDir()}
	id := strings.Repeat("a", 64)
	only := func(Item) bool { return true }
	for _, opt := range []LinkOptions{
		{ExpectPlan: id, DryRun: true},
		{ExpectPlan: id, Only: only},
		{WantPlanID: true, DryRun: true, Only: only},
		{WantPlanID: true, Only: only},
		{ExpectPlan: strings.ToUpper(id)},
		{ExpectPlan: id[:63]},
		{ExpectPlan: id + "\n"},
	} {
		res, err := s.Link(context.Background(), opt)
		if err == nil || errors.Is(err, ErrPlanChanged) || res.PlanID != "" || len(res.Actions) != 0 {
			t.Fatalf("%+v: res %+v err %v, want a refusal", opt, res, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, LockFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused Link touched the lock file: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the refused Link wrote into ENVMGR_HOME: %v %v", entries, err)
	}
}
