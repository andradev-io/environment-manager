package dotfiles

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// svc is the service of a world: its home, fake real home, ENVMGR_HOME and
// environment, with the manifest links written into the repository.
func (w world) svc(t *testing.T, links string) Service {
	t.Helper()
	write(t, filepath.Join(w.repo, ManifestFile), `{"links": [`+links+`]}`)
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	if err := s.Store.SaveConfig(Config{Dir: w.repo}); err != nil {
		t.Fatal(err)
	}
	return s
}

// guardedState is guarded for service tests: ENVMGR_HOME is the service's
// store, so its own state files (dotfiles*.json, the lock) may change there;
// nothing else may.
func (w world) guardedState(t *testing.T) func() {
	t.Helper()
	places := map[string]string{"~/.ssh": w.ssh, "ENVMGR_HOME": w.envmgr, "tools": w.tools, "repository": w.repo, "real home": w.realHome}
	snap := func(p string) map[string]string {
		m := snapshot(t, p)
		for k := range m {
			if strings.HasPrefix(k, "dotfiles") {
				delete(m, k)
			}
		}
		return m
	}
	before := map[string]map[string]string{}
	for k, p := range places {
		before[k] = snap(p)
	}
	return func() {
		t.Helper()
		for k, p := range places {
			sameSnapshot(t, k, before[k], snap(p))
		}
	}
}

const threeLinks = `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "keys", "dest": "~/k1"}, {"src": "sel", "dest": "~/k2"}`

func TestServiceLinkUnlinkRoundTrip(t *testing.T) {
	w := newWorld(t)
	s := w.svc(t, threeLinks)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	check := w.guardedState(t)
	defer check()

	dry, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true})
	if err != nil || len(dry.Actions) != 3 || !strings.HasPrefix(dry.Actions[0].Op, "would-") {
		t.Fatalf("dry run: %v %+v", err, dry.Actions)
	}
	if exists(filepath.Join(w.home, "k1")) {
		t.Fatal("dry run wrote")
	}
	res, err := s.Link(context.Background(), LinkOptions{Copy: true})
	if err != nil || res.Failed() != 0 {
		t.Fatalf("link: %v %+v", err, res.Actions)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, "k1")); string(b) != "evil key" {
		t.Fatalf("k1 = %q", b)
	}
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items {
		if !it.InPlace() {
			t.Errorf("%s is %s after link", it.Dest, it.State)
		}
	}
	u, err := s.Unlink(context.Background(), UnlinkOptions{Force: true})
	if err != nil || u.Recorded != 3 || u.Failed() != 0 {
		t.Fatalf("unlink: %v %+v", err, u)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# mine" {
		t.Fatalf("original not restored: %q", b)
	}
	if u, err := s.Unlink(context.Background(), UnlinkOptions{}); err != nil || u.Recorded != 0 {
		t.Fatalf("second unlink: %v %+v", err, u)
	}
}

func TestServiceNoRepository(t *testing.T) {
	w := newWorld(t)
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	if _, err := s.Plan(""); !errors.Is(err, ErrNoRepository) || !strings.Contains(err.Error(), "no dotfiles repository registered") {
		t.Fatalf("plan: %v", err)
	}
	if _, err := s.Link(context.Background(), LinkOptions{}); !errors.Is(err, ErrNoRepository) {
		t.Fatalf("link: %v", err)
	}
	if u, err := s.Unlink(context.Background(), UnlinkOptions{}); err != nil || u.Recorded != 0 {
		t.Fatalf("unlink: %v %+v", err, u)
	}
}

func TestServiceGuardsRealHome(t *testing.T) {
	w := newWorld(t)
	s := w.svc(t, `{"src": "keys", "dest": "$HOME/x"}, {"src": "sel", "dest": "`+filepath.ToSlash(w.realHome)+`"}`)
	check := w.guardedState(t)
	defer check()
	g := s.Guard(w.repo, w.home)
	if !samePath(g.RealHome, w.realHome) || !samePath(g.Home, w.home) {
		t.Fatalf("guard homes: %+v", g)
	}
	res, err := s.Link(context.Background(), LinkOptions{Copy: true})
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(res.Plan.Items[0].Dest, filepath.Join(w.home, "x")) {
		t.Errorf("$HOME means %s, not --home", res.Plan.Items[0].Dest)
	}
	if res.Plan.Items[1].State != StateRefused || res.Actions[1].Err == nil {
		t.Errorf("the real home as a destination: %s %v", res.Plan.Items[1].State, res.Actions[1].Err)
	}
}

func TestLockIsExclusive(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	unlock, err := st.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Lock(); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	unlock()
	unlock() // twice is harmless
	again, err := st.Lock()
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	again()
	if _, err := (Store{}).Lock(); err == nil {
		t.Fatal("lock without a folder accepted")
	}
}

// The service refuses to write while another holds the lock; a dry run and
// the plan still work.
func TestServiceRefusesWhileLocked(t *testing.T) {
	w := newWorld(t)
	s := w.svc(t, threeLinks)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	unlock, err := s.Store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, w.home)
	if _, err := s.Link(context.Background(), LinkOptions{Copy: true}); !errors.Is(err, ErrLocked) {
		t.Fatalf("link while locked: %v", err)
	}
	if _, err := s.Unlink(context.Background(), UnlinkOptions{Force: true}); !errors.Is(err, ErrLocked) {
		t.Fatalf("unlink while locked: %v", err)
	}
	if _, err := s.Register(w.repo); !errors.Is(err, ErrLocked) {
		t.Fatalf("register while locked: %v", err)
	}
	if res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true}); err != nil || len(res.Actions) != 3 {
		t.Fatalf("dry run while locked: %v %+v", err, res.Actions)
	}
	sameSnapshot(t, "home", before, snapshot(t, w.home))
	unlock()
	if res, err := s.Link(context.Background(), LinkOptions{Copy: true}); err != nil || res.Failed() != 0 {
		t.Fatalf("link after unlock: %v %+v", err, res.Actions)
	}
}

// TestLockHelperProcess is not a test: TestLockReleasedWhenHolderDies runs it
// in a child process that takes the lock and waits to be killed.
func TestLockHelperProcess(t *testing.T) {
	dir := os.Getenv("ENVMGR_TEST_LOCK_DIR")
	if dir == "" {
		t.Skip("helper process only")
	}
	if _, err := (Store{Dir: dir}).Lock(); err != nil {
		os.Stdout.WriteString("error " + err.Error() + "\n")
		os.Exit(3)
	}
	os.Stdout.WriteString("locked\n")
	time.Sleep(time.Minute)
	os.Exit(0)
}

func TestLockReleasedWhenHolderDies(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "ENVMGR_TEST_LOCK_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	line := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(out).ReadString('\n')
		line <- l
	}()
	select {
	case l := <-line:
		if strings.TrimSpace(l) != "locked" {
			t.Fatalf("helper: %q", l)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("helper did not take the lock")
	}
	if _, err := (Store{Dir: dir}).Lock(); !errors.Is(err, ErrLocked) {
		t.Fatalf("lock held by another process: %v", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	unlock, err := Store{Dir: dir}.Lock()
	if err != nil {
		t.Fatalf("lock after the holder died: %v", err)
	}
	unlock()
}

// A cancelled context starts no further entry: the current one is finished,
// the record keeps what was done, and the next run completes the rest.
func TestServiceLinkStopsOnCancel(t *testing.T) {
	w := newWorld(t)
	s := w.svc(t, threeLinks)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	check := w.guardedState(t)
	defer check()

	if _, err := s.Link(cancelled(), LinkOptions{Copy: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled before start: %v", err)
	}
	if exists(filepath.Join(w.home, "k1")) {
		t.Fatal("wrote after a cancel")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	s.Now = func() time.Time { // called once per entry, right before it is written
		calls++
		if calls == 2 {
			cancel()
		}
		return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	}
	res, err := s.Link(ctx, LinkOptions{Copy: true})
	if !errors.Is(err, context.Canceled) || len(res.Actions) != 2 {
		t.Fatalf("stop: %v, %d actions", err, len(res.Actions))
	}
	for _, a := range res.Actions {
		if a.Err != nil {
			t.Fatalf("%s: %v", a.Item.Dest, a.Err)
		}
	}
	if exists(filepath.Join(w.home, "k2")) {
		t.Fatal("the third entry was started after the cancel")
	}
	applied, _ := s.Store.LoadApplied()
	if len(applied.Links) != 2 {
		t.Fatalf("record: %+v", applied.Links)
	}
	for _, l := range applied.Links {
		if l.Intent != nil {
			t.Fatalf("unconfirmed entry after a clean stop: %+v", l)
		}
	}

	s.Now = nil
	res, err = s.Link(context.Background(), LinkOptions{Copy: true})
	if err != nil || res.Failed() != 0 || res.Actions[2].Op != "copied" {
		t.Fatalf("rerun: %v %+v", err, res.Actions)
	}
	u, err := s.Unlink(cancelled(), UnlinkOptions{Force: true})
	if !errors.Is(err, context.Canceled) || len(u.Actions) != 0 {
		t.Fatalf("unlink cancelled: %v %+v", err, u)
	}
	if u, err = s.Unlink(context.Background(), UnlinkOptions{Force: true}); err != nil || u.Failed() != 0 {
		t.Fatalf("unlink: %v %+v", err, u)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# mine" {
		t.Fatalf("original not restored: %q", b)
	}
}

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// Only picks the entries; the others are planned but untouched (no backup).
func TestServiceLinkOnly(t *testing.T) {
	w := newWorld(t)
	s := w.svc(t, threeLinks)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	res, err := s.Link(context.Background(), LinkOptions{Copy: true, Only: func(it Item) bool { return it.State == StateMissing }})
	if err != nil || len(res.Actions) != 2 || len(res.Plan.Items) != 3 {
		t.Fatalf("only: %v %d actions %d items", err, len(res.Actions), len(res.Plan.Items))
	}
	if b, _ := filepath.Glob(filepath.Join(w.home, ".zshrc.envmgr-bak-*")); len(b) != 0 {
		t.Fatalf("an entry left out was backed up: %v", b)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# mine" {
		t.Fatalf(".zshrc changed: %q", b)
	}
}

func TestInsideHome(t *testing.T) {
	w := newWorld(t)
	outside := filepath.Join(w.root, "outside")
	os.MkdirAll(outside, 0o755)
	links := `{"src": "keys", "dest": "~/k1"}, {"src": "sel", "dest": "~/.config/new/x"}, {"src": "prof", "dest": "` + filepath.ToSlash(filepath.Join(outside, "p")) + `"}`
	if runtime.GOOS == "windows" {
		junction(t, filepath.Join(w.home, "j"), outside)
	} else if err := os.Symlink(outside, filepath.Join(w.home, "j")); err != nil {
		t.Skip(err)
	}
	links += `, {"src": ".zshrc", "dest": "~/j/rc"}`
	s := w.svc(t, links)
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	want := []bool{true, true, false, false}
	for i, it := range p.Items {
		if got := p.Guard.InsideHome(it); got != want[i] {
			t.Errorf("%s (real %s): inside home = %v", it.Dest, it.Real, got)
		}
	}
	if p.Guard.InsideHome(Item{Dest: w.home}) {
		t.Error("an entry that was never located is inside home")
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"plain ~/.zshrc":    "plain ~/.zshrc",
		`C:\Users\a\.vimrc`: `C:\Users\a\.vimrc`,
		"día ✓":             "día ✓",
		"a\x1b[2Jb":         `a\x1b[2Jb`,
		"line\rover":        `line\x0dover`,
		"rtl\u202eexe.txt":  `rtl\u202eexe.txt`,
		"bad\xffbyte":       `bad\xffbyte`,
		"nl\n":              `nl\x0a`,
	} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteActionsAndItems(t *testing.T) {
	var b bytes.Buffer
	failed := WriteActions(&b, []Action{
		{Item: Item{Dest: "/h/a\x1b[31m"}, Op: "linked", Backup: "/h/a.envmgr-bak-1"},
		{Item: Item{Dest: "/h/b", Real: "/r/b"}, Op: "failed", Err: errors.New("boom\r")},
		{Item: Item{Dest: "/h/c"}, Op: "unlinked+restored", Backup: "/h/c.envmgr-bak-1", Note: "n"},
	})
	want := "linked                 /h/a\\x1b[31m  (backup: /h/a.envmgr-bak-1)\n" +
		"failed                 /h/b  (real path: /r/b)  ERROR: boom\\x0d\n" +
		"unlinked+restored      /h/c  (n)\n"
	if failed != 1 || b.String() != want {
		t.Fatalf("failed %d\n%q\nwant\n%q", failed, b.String(), want)
	}
	b.Reset()
	bad := WriteItems(&b, []Item{
		{Link: Link{Src: "x"}, Dest: "/h/x", State: StateOK},
		{Link: Link{Src: "y"}, Dest: "/h/y", State: StateConflict, Detail: "exists"},
		{Link: Link{Src: "z"}, Dest: "~/z", State: StateSkipped},
	})
	want = "ok           x -> /h/x\nconflict     y -> /h/y  (exists)\nskipped      z -> ~/z\n"
	if bad != 1 || b.String() != want {
		t.Fatalf("bad %d\n%q\nwant\n%q", bad, b.String(), want)
	}
}

func TestRedactSource(t *testing.T) {
	for in, want := range map[string]string{
		"https://user:tok@github.com/a/b.git": "https://***@github.com/a/b.git",
		"https://tok@github.com/a/b.git":      "https://***@github.com/a/b.git",
		"https://github.com/a/b.git":          "https://github.com/a/b.git",
		"ssh://git@github.com/a/b.git":        "ssh://git@github.com/a/b.git",
		"ssh://git:pw@host/a.git":             "ssh://***@host/a.git",
		"git@github.com:a/b.git":              "git@github.com:a/b.git",
		"/home/me/dotfiles":                   "/home/me/dotfiles",
		`C:\src\dotfiles`:                     `C:\src\dotfiles`,
	} {
		if got := RedactSource(in); got != want {
			t.Errorf("RedactSource(%q) = %q, want %q", in, got, want)
		}
	}
}
