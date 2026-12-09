package dotfiles

// Phase E, section 3 of the design note: RepoState reads the repository's
// git state with one hardened, read-only git status.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRepoStateOfARealRepository(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	ctx := context.Background()
	st, err := rw.s.RepoState(ctx, "", GitOptions{})
	head := rw.head(t)
	if err != nil || st != (RepoState{Git: true, Branch: "main", Head: head[:12], Upstream: "origin/main"}) {
		t.Fatalf("clean: %+v %v", st, err)
	}

	// ahead: a local commit; behind: a commit on origin, once fetched (no
	// fetch runs in RepoState)
	write(t, filepath.Join(rw.clone, "local"), "x")
	gitIn(t, rw.clone, "add", "local")
	gitIn(t, rw.clone, "commit", "-qm", "local")
	rw.push(t, ".zshrc", "# zsh v2")
	if st, err = rw.s.RepoState(ctx, "", GitOptions{}); err != nil || st.Ahead != 1 || st.Behind != 0 {
		t.Fatalf("before the fetch: %+v %v", st, err)
	}
	gitIn(t, rw.clone, "fetch", "-q")
	if st, err = rw.s.RepoState(ctx, "", GitOptions{}); err != nil || st.Ahead != 1 || st.Behind != 1 {
		t.Fatalf("after the fetch: %+v %v", st, err)
	}

	// dirty: changed tracked files count, untracked files do not
	write(t, filepath.Join(rw.clone, ".zshrc"), "# edited")
	write(t, filepath.Join(rw.clone, ManifestFile), `{"links": [{"src": ".zshrc", "dest": "~/.bashrc"}]}`)
	write(t, filepath.Join(rw.clone, "untracked"), "x")
	if st, err = rw.s.RepoState(ctx, "", GitOptions{}); err != nil || st.Dirty != 2 {
		t.Fatalf("dirty: %+v %v", st, err)
	}
	if err := st.CheckPull(); !errors.Is(err, ErrRepoDirty) {
		t.Fatalf("CheckPull of a dirty tree: %v", err)
	}

	// detached: no upstream
	gitIn(t, rw.clone, "checkout", "-q", "--", ".")
	gitIn(t, rw.clone, "checkout", "-q", "--detach")
	if st, err = rw.s.RepoState(ctx, "", GitOptions{}); err != nil || st.Branch != "(detached)" || st.Upstream != "" {
		t.Fatalf("detached: %+v %v", st, err)
	}
	if err := st.CheckPull(); !errors.Is(err, ErrNoUpstream) {
		t.Fatalf("CheckPull detached: %v", err)
	}
}

func TestRepoStateBeforeTheFirstCommit(t *testing.T) {
	gitSandbox(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	s := Service{Store: Store{Dir: t.TempDir()}}
	st, err := s.RepoState(context.Background(), repo, GitOptions{})
	if err != nil || !st.Git || st.Head != "" || st.Branch == "" || st.Upstream != "" {
		t.Fatalf("initial: %+v %v", st, err)
	}
	if h, err := s.planHead(context.Background(), repo); err != nil || h != "" {
		t.Fatalf("plan HEAD before the first commit: %q %v", h, err)
	}
}

// RepoState runs git status with GIT_OPTIONAL_LOCKS=0: it takes no index
// lock and never rewrites the index, even where a plain git status would.
func TestRepoStateLeavesTheIndexAlone(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	index := filepath.Join(rw.clone, ".git", "index")
	stale := func() {
		t.Helper()
		// a stat change without a content change: git status refreshes the
		// entry and, when it may, writes the index back
		f := filepath.Join(rw.clone, ".zshrc")
		when := time.Now().Add(-time.Hour)
		if err := os.Chtimes(f, when, when); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(index, old, old); err != nil {
			t.Fatal(err)
		}
	}
	snap := func() (time.Time, []byte) {
		t.Helper()
		fi, err := os.Stat(index)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(index)
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime(), b
	}

	stale()
	mt, b := snap()
	if st, err := rw.s.RepoState(context.Background(), "", GitOptions{}); err != nil || st.Dirty != 0 {
		t.Fatalf("RepoState: %+v %v", st, err)
	}
	if mt2, b2 := snap(); !mt2.Equal(mt) || !bytes.Equal(b, b2) {
		t.Fatalf("RepoState rewrote the index (%v -> %v)", mt, mt2)
	}
	if _, err := os.Lstat(index + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("index.lock left behind: %v", err)
	}

	// the control: a plain git status rewrites it
	gitIn(t, rw.clone, "status", "--porcelain")
	if mt2, b2 := snap(); mt2.Equal(mt) && bytes.Equal(b, b2) {
		t.Skip("a plain git status did not rewrite the index here either; the test proves nothing")
	}
}

func TestStatusParser(t *testing.T) {
	parse := func(out string) (RepoState, error) {
		p := &statusParser{}
		// written in odd pieces, as a pipe may deliver it
		for len(out) > 0 {
			n := min(7, len(out))
			p.Write([]byte(out[:n]))
			out = out[n:]
		}
		return p.result()
	}
	const oid = "3f2a9c1d0e4b5a6978877665544332211aabbccd"
	sha256oid := strings.Repeat("ab", 32)
	full := "# branch.oid " + oid + "\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +3 -2\n" +
		"1 .M N... 100644 100644 100644 " + oid + " " + oid + " a\n" +
		"2 R. N... 100644 100644 100644 " + oid + " " + oid + " R100 b\tc\n" +
		"u UU N... 100644 100644 100644 100644 " + oid + " " + oid + " " + oid + " d\n" +
		"? untracked\n! ignored\n# stash 2\n"
	if st, err := parse(full); err != nil || st != (RepoState{Git: true, Branch: "main", Head: oid[:12], Upstream: "origin/main", Ahead: 3, Behind: 2, Dirty: 3}) {
		t.Fatalf("full: %+v %v", st, err)
	}
	if st, err := parse("# branch.oid " + sha256oid + "\n# branch.head main"); err != nil || st.Head != sha256oid[:12] {
		t.Fatalf("sha256, no final newline: %+v %v", st, err)
	}
	// an upstream is never a URL or a path
	for _, up := range []string{
		"https://user:secret@host/x/main", "user@host/main", "host:path/main", `c:\x`, `a\b`, "ssh://h/r", "a\x1b[2Jb", "bad\xffbyte",
	} {
		st, err := parse("# branch.oid " + oid + "\n# branch.head main\n# branch.upstream " + up + "\n")
		if err != nil || st.Upstream != "" {
			t.Errorf("upstream %q kept as %q (%v)", up, st.Upstream, err)
		}
	}
	for name, out := range map[string]string{
		"no headers":   "1 .M N... a\n",
		"no head":      "# branch.oid " + oid + "\n",
		"empty head":   "# branch.oid " + oid + "\n# branch.head \n",
		"bad oid":      "# branch.oid 3f2a\n# branch.head main\n",
		"upper oid":    "# branch.oid " + strings.ToUpper(oid) + "\n# branch.head main\n",
		"bad ab":       "# branch.oid " + oid + "\n# branch.head main\n# branch.ab 3 2\n",
		"negative ab":  "# branch.oid " + oid + "\n# branch.head main\n# branch.ab +3 --2\n",
		"long header":  "# branch.oid " + oid + "\n# branch.head " + strings.Repeat("x", maxStatusLine+1) + "\n",
		"empty output": "",
	} {
		if st, err := parse(out); err == nil {
			t.Errorf("%s: accepted as %+v", name, st)
		}
	}
	// a long entry line still counts once, and only its start is kept
	long := "# branch.oid " + oid + "\n# branch.head main\n1 .M N... " + strings.Repeat("p", 3*maxStatusLine) + "\n"
	p := &statusParser{}
	p.Write([]byte(long))
	if st, err := p.result(); err != nil || st.Dirty != 1 || cap(p.line) > 2*maxStatusLine {
		t.Fatalf("long entry: %+v %v (buffer %d)", st, err, cap(p.line))
	}
}

func TestCheckPull(t *testing.T) {
	ok := RepoState{Git: true, Branch: "main", Head: "3f2a9c1d0e4b", Upstream: "origin/main"}
	if err := ok.CheckPull(); err != nil {
		t.Fatal(err)
	}
	for want, st := range map[error]RepoState{
		ErrNotGit:     {},
		ErrNoUpstream: {Git: true, Branch: "main"},
		ErrRepoDirty:  {Git: true, Branch: "main", Upstream: "origin/main", Dirty: 1},
	} {
		if err := st.CheckPull(); !errors.Is(err, want) {
			t.Errorf("%+v: %v, want %v", st, err, want)
		}
	}
}

// A deadline that passed before git could start gives the same error as one
// that stopped git (ErrGitTimeout, matching context.DeadlineExceeded too),
// for RepoState and for the hardened pull's guards; git does not run. A
// cancelled context gives its own error.
func TestRepoStateDeadlineAlreadyPassed(t *testing.T) {
	_, s := fakeRepo(t)
	rec := fakeGit(t, fakeGitClean)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := s.RepoState(ctx, "", GitOptions{}); !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RepoState: %v", err)
	}
	if _, err := s.Pull(ctx, "", &bytes.Buffer{}, GitOptions{Hardened: true}); !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hardened pull: %v", err)
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, err := s.RepoState(cctx, "", GitOptions{}); !errors.Is(err, context.Canceled) || errors.Is(err, ErrGitTimeout) {
		t.Fatalf("RepoState, cancelled: %v", err)
	}
	if calls := rec.calls(t); len(calls) != 0 {
		t.Fatalf("git ran: %q", argvs(calls))
	}
}
