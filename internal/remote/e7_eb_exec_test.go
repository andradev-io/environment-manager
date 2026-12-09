package remote

// Gate E7, package eb: the dotfiles executor. The repository block is extra
// to an answer, so it never costs the answer its success (finding 12), and a
// pull checks the registration only under the dotfiles lock (finding 13).

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// accepted fails t unless the hub's check takes res as the answer to job
// unchanged.
func accepted(t *testing.T, job Job, res Result) {
	t.Helper()
	out, err := checkDotfilesAnswer(job, res)
	if err != nil {
		t.Fatalf("%s: the hub refuses the answer: %v", job.Op, err)
	}
	if out.OK != res.OK || out.Code != res.Code || !reflect.DeepEqual(out.Dotfiles, res.Dotfiles) {
		t.Fatalf("%s: the hub changed the answer: %+v, from %+v", job.Op, out, res)
	}
}

var (
	longBranch   = strings.Repeat("b", dotfilesMaxStringBytes+1)
	longUpstream = "origin/" + strings.Repeat("u", dotfilesMaxStringBytes)
	// ctlBranch is within the cap as read, past it once escaped.
	ctlBranch = strings.Repeat("\x01", dotfilesMaxStringBytes/4+1)
)

// A branch name past the field cap (as read or once escaped) leaves the
// branch out of the repository block of status and plan; an upstream past it
// too leaves the block out. The answer stays a success either way.
func TestDotfilesRepoBlockOverLimits(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	for _, tc := range []struct {
		name, branch, upstream string
		block                  bool
	}{
		{"long branch", longBranch, "origin/main", true},
		{"escaped branch", ctlBranch, "origin/main", true},
		{"long branch and upstream", longBranch, longUpstream, false},
	} {
		rb.stateHook = func(st *dotfiles.RepoState, err *error) {
			*st, *err = dotfiles.RepoState{Git: true, Branch: tc.branch, Head: "0123456789ab", Upstream: tc.upstream, Ahead: 2, Behind: 1}, nil
		}
		for _, job := range []Job{{Op: OpDotfilesStatus}, {Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}} {
			res := ExecuteJobContext(context.Background(), tg, job)
			if !res.OK || res.Dotfiles == nil || len(res.Dotfiles.Entries) != 1 {
				t.Fatalf("%s, %s: %+v", tc.name, job.Op, res)
			}
			r := res.Dotfiles.Repo
			switch {
			case !tc.block && r != nil:
				t.Fatalf("%s, %s: repo %+v", tc.name, job.Op, r)
			case tc.block && (r == nil || !r.Git || r.Branch != "" || r.Head != "0123456789ab" || r.Upstream != tc.upstream || r.Ahead != 2 || r.Behind != 1):
				t.Fatalf("%s, %s: repo %+v", tc.name, job.Op, r)
			}
			accepted(t, job, res)
		}
	}
}

// A pull reads the registration only once it holds the dotfiles lock: a
// register that lands while the pull waits for the lock is the one checked,
// so git never runs in a folder no check saw.
func TestDotfilesPullChecksRegistrationUnderLock(t *testing.T) {
	w, _ := gitDotWorld(t)
	rb := recordBackend(t)
	pull := Job{Op: OpDotfilesPull}
	rb.lockHook = func() {
		// `envmgr dotfiles register` of a folder that breaks a safety rule
		if err := w.svc.Store.SaveConfig(dotfiles.Config{Dir: w.home}); err != nil {
			t.Error(err)
		}
	}
	res := ExecuteJobContext(context.Background(), w.target(RoleReadWrite), pull)
	if res.OK || res.Code != CodeRepoRefused || res.Dotfiles != nil {
		t.Fatalf("pull after a register of a refused folder: %+v", res)
	}
	if calls := rb.took(); indexOf(calls, "lock") != 0 || indexOf(calls, "state") >= 0 || indexOf(calls, "pull") >= 0 {
		t.Fatalf("pull calls: %v", calls)
	}
	accepted(t, pull, res)

	rb.lockHook = nil
	w.register(t)
	rb.reset()
	res = ExecuteJobContext(context.Background(), w.target(RoleReadWrite), pull)
	if !res.OK {
		t.Fatalf("pull: %+v", res)
	}
	if calls := rb.took(); indexOf(calls, "lock") != 0 || indexOf(calls, "checkrepo") < 0 || indexOf(calls, "checkrepo") > indexOf(calls, "state") {
		t.Fatalf("pull calls: %v", calls)
	}
	accepted(t, pull, res)
}

// A pull that completed is answered as one whatever its repository block:
// pulled always, the block without the branch or left out.
func TestDotfilesPullRepoBlockOverLimits(t *testing.T) {
	w, upstream := gitDotWorld(t)
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	pull := Job{Op: OpDotfilesPull}
	for i, tc := range []struct {
		branch, upstream string
		block            bool
	}{
		{longBranch, "origin/main", true},
		{longBranch, longUpstream, false},
	} {
		writeTestFile(t, filepath.Join(upstream, ".zshrc"), "# zsh v"+string(rune('2'+i))+"\n")
		gitRun(t, upstream, "commit", "-qam", "next")
		want := gitRun(t, upstream, "rev-parse", "HEAD")[:dotfilesShortHex]
		rb.reset()
		rb.stateHook = func(st *dotfiles.RepoState, err *error) {
			if *err == nil && rb.has("pull") { // the state after the pull
				st.Branch, st.Upstream = tc.branch, tc.upstream
			}
		}
		res := ExecuteJobContext(context.Background(), tg, pull)
		if !res.OK || res.Dotfiles == nil || res.Dotfiles.Pulled == nil || res.Dotfiles.Pulled.To != want || res.Dotfiles.Pulled.From == want {
			t.Fatalf("pull %d: %+v %+v", i, res, res.Dotfiles)
		}
		r := res.Dotfiles.Repo
		switch {
		case !tc.block && r != nil:
			t.Fatalf("pull %d: repo %+v", i, r)
		case tc.block && (r == nil || !r.Git || r.Branch != "" || r.Head != want || r.Upstream != "origin/main"):
			t.Fatalf("pull %d: repo %+v", i, r)
		}
		accepted(t, pull, res)
	}
}
