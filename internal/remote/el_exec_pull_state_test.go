package remote

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// A pull that succeeded but whose state read after it failed (the deadline
// came, git stumbled) is not reported failed: the pull may have moved HEAD.
// The read is asked once more on its own short deadline; when that fails
// too the answer is stopped (the job's outcome is not known), which the hub
// accepts without a Pulled block.
func TestDotfilesPullAfterStateUnread(t *testing.T) {
	w, upstream := gitDotWorld(t)
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	writeTestFile(t, upstream+"/.zshrc", "# zsh v2\n")
	gitRun(t, upstream, "commit", "-qam", "two")
	want := gitRun(t, upstream, "rev-parse", "HEAD")[:dotfilesShortHex]

	// The first read after the pull fails; the second one answers.
	failures := 1
	rb.stateHook = func(st *dotfiles.RepoState, err *error) {
		if rb.has("pull") && failures > 0 {
			failures--
			*st, *err = dotfiles.RepoState{}, fmt.Errorf("reading the repository state: %w", context.DeadlineExceeded)
		}
	}
	job := Job{Op: OpDotfilesPull}
	res := ExecuteJobContext(context.Background(), tg, job)
	if !res.OK || res.Dotfiles == nil || res.Dotfiles.Pulled == nil || res.Dotfiles.Pulled.To != want {
		t.Fatalf("pull with one failed read after it: %+v", res)
	}
	accepted(t, job, res)

	// Both reads fail: stopped, not failed.
	writeTestFile(t, upstream+"/.zshrc", "# zsh v3\n")
	gitRun(t, upstream, "commit", "-qam", "three")
	rb.reset()
	rb.stateHook = func(st *dotfiles.RepoState, err *error) {
		if rb.has("pull") {
			*st, *err = dotfiles.RepoState{}, errors.New("reading the repository state failed")
		}
	}
	res = ExecuteJobContext(context.Background(), tg, job)
	if res.OK || res.Code != CodeStopped || res.Error != dotfilesTexts[CodeStopped] || res.Dotfiles == nil || res.Dotfiles.Pulled != nil {
		t.Fatalf("pull with no state after it: %+v", res)
	}
	accepted(t, job, res)
	if got := gitRun(t, w.repo, "rev-parse", "HEAD")[:dotfilesShortHex]; got != gitRun(t, upstream, "rev-parse", "HEAD")[:dotfilesShortHex] {
		t.Fatalf("the pull did not land: %s", got)
	}
}
