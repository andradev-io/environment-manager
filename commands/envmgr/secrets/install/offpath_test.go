package install

import (
	"strings"
	"testing"

	gt "github.com/andradev-io/environment-manager/internal/packages/gopassinstall/gopasstest"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

const offText = "gopass is installed by brew, but not found on this PATH"

// offPathHarness: macOS, brew reports gopass installed, the gopass check
// finds none on this PATH (the world's default Before: not installed).
func offPathHarness(t *testing.T) *harness {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.w.Runner.Installed[gt.Key(pkgid.Brew, "gopass")] = true
	return h
}

// git missing: git installs, then the off-PATH text and exit 3.
func TestOffPathGitMissing(t *testing.T) {
	h := offPathHarness(t)
	h.terminal = false
	code, _, stderr := h.run("--yes")
	if code != 3 {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	if got := strings.Join(h.w.Runner.Attached(), "\n"); !strings.HasSuffix(got, "brew install --formula git") || strings.Contains(got, "gopass") {
		t.Errorf("ran %q", got)
	}
	last := strings.LastIndex(stderr, offText)
	if last < 0 || last < strings.Index(stderr, "installed 1") || !strings.Contains(stderr[last:], "envmgr secrets status") {
		t.Errorf("off-PATH text not after the run:\n%s", stderr)
	}

	// Attended: the text comes before the question too.
	h2 := offPathHarness(t)
	h2.answers = []bool{true}
	code, _, stderr = h2.run()
	q := strings.Index(stderr, "Run these commands?")
	if code != 3 || len(h2.asked) != 1 || !strings.Contains(stderr, offText) {
		t.Errorf("attended: exit %d asked %v\n%s", code, h2.asked, stderr)
	}
	if first := strings.Index(stderr, offText); q >= 0 && first > q {
		t.Errorf("text after the question:\n%s", stderr)
	}
}

// Nothing missing: nothing runs, the summary says gopass is off PATH, exit 3.
func TestOffPathNothingMissing(t *testing.T) {
	h := offPathHarness(t)
	h.w.Runner.Installed[gt.Key(pkgid.Brew, "git")] = true
	h.terminal = false
	code, _, stderr := h.run("--yes")
	if code != 3 || len(h.w.Runner.Attached()) != 0 || !strings.Contains(stderr, offText) {
		t.Errorf("exit %d ran %v\n%s", code, h.w.Runner.Attached(), stderr)
	}
}

// No at the question: nothing runs, exit 0 as documented ("no" is 0), and
// the text was shown before the question.
func TestOffPathRefused(t *testing.T) {
	h := offPathHarness(t)
	code, _, stderr := h.run()
	if code != 0 || len(h.w.Runner.Attached()) != 0 || !strings.Contains(stderr, offText) || !strings.Contains(stderr, "Nothing was installed") {
		t.Errorf("exit %d ran %v\n%s", code, h.w.Runner.Attached(), stderr)
	}
}

// A failed git install keeps exit 1; the text is still shown.
func TestOffPathFailedInstallIsOne(t *testing.T) {
	h := offPathHarness(t)
	h.terminal = false
	h.w.Runner.InstallExit[gt.Key(pkgid.Brew, "git")] = 1
	code, _, stderr := h.run("--yes")
	if code != 1 || !strings.Contains(stderr, offText) {
		t.Errorf("exit %d\n%s", code, stderr)
	}
}

// --plan keeps exit 0 and shows the text.
func TestOffPathPlan(t *testing.T) {
	h := offPathHarness(t)
	h.terminal = false
	code, _, stderr := h.run("--plan")
	if code != 0 || !strings.Contains(stderr, "Note: "+offText) || len(h.w.Runner.Attached()) != 0 {
		t.Errorf("exit %d\n%s", code, stderr)
	}
}

// A normal install (gopass not installed anywhere): unchanged, exit 0, no
// off-PATH text.
func TestNormalInstallHasNoOffPathText(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.terminal = false
	code, _, stderr := h.run("--yes")
	if code != 0 || strings.Contains(stderr, "not found on this PATH") {
		t.Errorf("exit %d\n%s", code, stderr)
	}
	if got := strings.Join(h.w.Runner.Attached(), "\n"); !strings.Contains(got, "brew install --formula gopass") {
		t.Errorf("ran %q", got)
	}
}
