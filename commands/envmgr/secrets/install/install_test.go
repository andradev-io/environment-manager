package install

import (
	"bytes"
	gocontext "context"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	gt "github.com/andradev-io/environment-manager/internal/packages/gopassinstall/gopasstest"
	pinstall "github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/spf13/cobra"
)

// harness runs `secrets install` against a pretend machine. No package
// manager, sudo or gopass is ever started.
type harness struct {
	t        *testing.T
	w        *gt.World
	terminal bool
	answers  []bool // confirm answers, in order (missing: no)
	asked    []string
	onAsk    func(ctx gocontext.Context) error
	sigs     chan os.Signal
	exited   chan int
	stdin    *os.File
}

func newHarness(t *testing.T, fx gt.Fixture) *harness {
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return &harness{t: t, w: gt.NewWorld(t, fx), terminal: true, sigs: make(chan os.Signal, 4), exited: make(chan int, 4), stdin: f}
}

func (h *harness) deps() deps {
	var mu sync.Mutex
	return deps{
		service:  func() *packages.Service { return h.w.Service },
		host:     h.w.Host,
		status:   h.w.Status,
		terminal: func() bool { return h.terminal },
		stdin:    func() *os.File { return h.stdin },
		discard:  func(io.Writer) error { return nil },
		confirm: func(ctx gocontext.Context, w io.Writer, q string) (bool, error) {
			mu.Lock()
			h.asked = append(h.asked, q)
			mu.Unlock()
			if h.onAsk != nil {
				if err := h.onAsk(ctx); err != nil {
					return false, err
				}
			}
			if len(h.answers) == 0 {
				return false, nil
			}
			a := h.answers[0]
			h.answers = h.answers[1:]
			return a, nil
		},
		signals: h.sigs,
		exit:    func(code int) { h.exited <- code },
	}
}

// run executes the command and returns the exit code, stdout and stderr.
func (h *harness) run(args ...string) (int, string, string) {
	h.t.Helper()
	root := &cobra.Command{Use: "secrets", SilenceErrors: true, SilenceUsage: true}
	newCommand(nil, root, h.deps())
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"install"}, args...))
	_, err := root.ExecuteC()
	code := exitcode.Report(&errb, err)
	if out.Len() != 0 {
		h.t.Errorf("stdout is not empty (%d bytes): %q", out.Len(), out.String())
	}
	return code, out.String(), errb.String()
}

var idLine = regexp.MustCompile(`Plan id: ([0-9a-f]{64})`)

func TestPlanPrintsPlanAndID(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.terminal = false
	code, _, stderr := h.run("--plan")
	if code != 0 || !idLine.MatchString(stderr) || !strings.Contains(stderr, "brew install --formula gopass") {
		t.Fatalf("code %d:\n%s", code, stderr)
	}
	if len(h.w.Runner.Attached()) != 0 || len(h.asked) != 0 {
		t.Error("--plan ran or asked something")
	}

	// --expect-plan with that id runs without a question (attended: a
	// terminal is needed).
	id := idLine.FindStringSubmatch(stderr)[1]
	h.terminal = true
	code, _, stderr = h.run("--expect-plan", id)
	if code != 0 || len(h.asked) != 0 || len(h.w.Runner.Attached()) != 2 {
		t.Errorf("expect-plan: code %d, asked %v, ran %v\n%s", code, h.asked, h.w.Runner.Attached(), stderr)
	}
}

func TestExpectPlanMismatch(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	code, _, stderr := h.run("--expect-plan", strings.Repeat("a", 64))
	if code != 2 || !strings.Contains(stderr, "plan changed") || !strings.Contains(stderr, "brew install") {
		t.Errorf("code %d\n%s", code, stderr)
	}
	if len(h.w.Runner.Attached()) != 0 {
		t.Error("ran something")
	}
	// The id of an unattended plan does not match an attended run.
	h.terminal = false
	_, _, s := h.run("--plan", "--yes")
	id := idLine.FindStringSubmatch(s)[1]
	h.terminal = true
	if code, _, _ := h.run("--expect-plan", id); code != 2 {
		t.Errorf("--yes id accepted by an attended run: %d", code)
	}
	if code, _, _ := h.run("--expect-plan", id, "--yes"); code != 0 {
		t.Errorf("--yes id refused by --yes: %d", code)
	}
}

func TestNoTerminal(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.terminal = false
	for _, args := range [][]string{nil, {"--expect-plan", strings.Repeat("a", 64)}} {
		code, _, stderr := h.run(args...)
		if code != 2 || !strings.Contains(stderr, "needs a terminal") {
			t.Errorf("%v: code %d\n%s", args, code, stderr)
		}
	}
	if len(h.w.Runner.Queries())+len(h.w.Runner.Attached())+h.w.Checks() != 0 {
		t.Error("something ran without a terminal")
	}
}

func TestYesRunsUnattended(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.terminal = false
	ready := secretcheck.StoreStatus{State: secretcheck.Ready, Version: "1.17.5"}
	h.w.AfterStatus = &ready
	code, _, stderr := h.run("--yes")
	if code != 0 || !strings.Contains(stderr, "is ready") {
		t.Fatalf("code %d\n%s", code, stderr)
	}
	for _, s := range h.w.Runner.AttachedSpecs() {
		if s.Stdin != nil {
			t.Errorf("unattended %s got a stdin", s.Path)
		}
	}
	if len(h.asked) != 0 {
		t.Error("--yes asked")
	}
}

func TestAnswerNo(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	code, _, stderr := h.run()
	if code != 0 || len(h.asked) != 1 || !strings.Contains(stderr, "Nothing was installed") {
		t.Errorf("code %d asked %v\n%s", code, h.asked, stderr)
	}
	if len(h.w.Runner.Attached()) != 0 {
		t.Error("ran after no")
	}
}

func TestAnswerYesAttended(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "windows-winget"))
	h.answers = []bool{true}
	code, _, stderr := h.run()
	// gnupg has no confirmed id: manual, so 3.
	if code != 3 || !strings.Contains(stderr, "Open a new terminal") || !strings.Contains(stderr, "gnupg") {
		t.Errorf("code %d\n%s", code, stderr)
	}
	specs := h.w.Runner.AttachedSpecs()
	if len(specs) != 2 {
		t.Fatalf("ran %v", h.w.Runner.Attached())
	}
	for _, s := range specs {
		if s.Stdin != h.stdin {
			t.Errorf("attended %s did not get the terminal", s.Path)
		}
	}
	if strings.Contains(stderr, "secrets install gnupg") || strings.Contains(stderr, "secrets install gopass") {
		t.Errorf("retry text:\n%s", stderr)
	}
}

func TestDebianYesIsManual(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "debian-13"))
	h.terminal = false
	code, _, stderr := h.run("--yes")
	if code != 3 || !strings.Contains(stderr, "packages.gopass.pw") {
		t.Errorf("code %d\n%s", code, stderr)
	}
	if len(h.w.Runner.Attached()) != 0 {
		t.Errorf("ran %v on Debian", h.w.Runner.Attached())
	}
	// gopass is never asked of apt. git is apt's (its exact-name check is
	// proven): without sudo only its presence is asked, and it needs a person.
	if q := h.w.Runner.QueriesAbout("gopass"); len(q) != 0 {
		t.Errorf("queried %v", q)
	}
	for _, q := range h.w.Runner.Queries() {
		if !strings.HasPrefix(q, manager.DpkgQueryPath+" ") || !strings.HasSuffix(q, " -- git") {
			t.Errorf("queried %s on Debian", q)
		}
	}
	if !regexp.MustCompile(`needs you\s+git\s`).MatchString(stderr) {
		t.Errorf("git is not reported as needing a person:\n%s", stderr)
	}
}

// Debian with sudo, attended: the question covers only git's apt command;
// "yes" installs git with apt, gopass stays manual with its setup text, exit
// 3; "no" installs nothing and is 0 (as for every "no"). Without package
// lists nothing is asked or installed and git fails: exit 1.
func TestDebianAttendedInstallsOnlyGit(t *testing.T) {
	sudo := func() pinstall.Sudo { return pinstall.Sudo{Path: "/usr/bin/sudo", RootDir: "/"} }
	aptGit := "/usr/bin/sudo -- " + manager.AptPath + " install --no-remove -y -- git"

	h := newHarness(t, gt.Machine(t, "debian-13"))
	h.w.Host.Sudo = sudo
	h.answers = []bool{true}
	code, _, stderr := h.run()
	if code != 3 || len(h.asked) != 1 || h.asked[0] != "Run these commands?" {
		t.Errorf("yes: code %d asked %q\n%s", code, h.asked, stderr)
	}
	if !slices.Equal(h.w.Runner.Attached(), []string{"/usr/bin/sudo -v", aptGit, "/usr/bin/sudo -k"}) {
		t.Errorf("yes: ran %q", h.w.Runner.Attached())
	}
	if !strings.Contains(stderr, "envmgr never installs gopass with apt") || !strings.Contains(stderr, "packages.gopass.pw") ||
		strings.Contains(stderr, manager.AptPath+" install --no-remove -y -- gopass") {
		t.Errorf("yes: plan text:\n%s", stderr)
	}
	if !regexp.MustCompile(`needs you\s+gopass\s`).MatchString(stderr) || !strings.Contains(stderr, "installed 1") {
		t.Errorf("yes: summary:\n%s", stderr)
	}
	if q := h.w.Runner.QueriesAbout("gopass"); len(q) != 0 {
		t.Errorf("queried %v", q)
	}

	hn := newHarness(t, gt.Machine(t, "debian-13"))
	hn.w.Host.Sudo = sudo
	code, _, stderr = hn.run()
	if code != 0 || len(hn.asked) != 1 || len(hn.w.Runner.Attached()) != 0 || !strings.Contains(stderr, "Nothing was installed") {
		t.Errorf("no: code %d asked %q ran %v\n%s", code, hn.asked, hn.w.Runner.Attached(), stderr)
	}

	hl := newHarness(t, gt.Machine(t, "debian-13"))
	hl.w.Host.Sudo = sudo
	hl.w.Runner.NotInRepos[gt.Key(pkgid.Apt, "git")] = true
	hl.answers = []bool{true}
	code, _, stderr = hl.run()
	if code != 1 || len(hl.asked) != 0 || len(hl.w.Runner.Attached()) != 0 || !strings.Contains(stderr, "packages.gopass.pw") {
		t.Errorf("no lists: code %d asked %q ran %v\n%s", code, hl.asked, hl.w.Runner.Attached(), stderr)
	}
}

func TestFailureIsOne(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.terminal = false
	h.w.Runner.InstallExit[gt.Key(pkgid.Brew, "gopass")] = 1
	code, _, stderr := h.run("--yes")
	if code != 1 || len(h.w.Runner.Attached()) != 2 {
		t.Errorf("code %d ran %v\n%s", code, h.w.Runner.Attached(), stderr)
	}
}

func TestRefusals(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	for _, args := range [][]string{
		{"--via", "apt-get"},
		{"--via", ""},
		{"--expect-plan", ""},
		{"--expect-plan", "nothex"},
		{"--plan", "--expect-plan", strings.Repeat("a", 64)},
		{"gopass"},
		{"--bogus"},
	} {
		code, _, stderr := h.run(args...)
		if code != 2 {
			t.Errorf("%q: code %d\n%s", args, code, stderr)
		}
	}
	if len(h.w.Runner.Attached()) != 0 {
		t.Error("a refusal ran something")
	}
}

func TestSudoEnvmgrRefused(t *testing.T) {
	fx := gt.Machine(t, "fedora-43")
	fx.Machine.Privilege.Root = true
	fx.Machine.Privilege.SudoUser = "ana"
	h := newHarness(t, fx)
	code, _, stderr := h.run("--yes")
	if code != 2 || !strings.Contains(stderr, "sudo") {
		t.Errorf("code %d\n%s", code, stderr)
	}
}

func TestLockHeld(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.terminal = false
	release := make(chan struct{})
	started := make(chan struct{})
	h.w.Runner.OnAttach = func(proc.Spec) {
		select {
		case <-started:
		default:
			close(started)
			<-release
		}
	}
	done := make(chan int)
	go func() { c, _, _ := h.run("--yes"); done <- c }()
	<-started
	h2 := &harness{t: t, w: h.w, terminal: false, sigs: make(chan os.Signal, 1), exited: make(chan int, 1), stdin: h.stdin}
	code, _, stderr := h2.run("--yes")
	close(release)
	if code != 2 || !strings.Contains(stderr, "another envmgr package install is running") {
		t.Errorf("second run: code %d\n%s", code, stderr)
	}
	if c := <-done; c != 0 {
		t.Errorf("first run: %d", c)
	}
}

// Ctrl-C at the question: nothing is installed, 130.
func TestInterruptAtQuestion(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.onAsk = func(ctx gocontext.Context) error {
		h.sigs <- os.Interrupt
		<-ctx.Done()
		return ctx.Err()
	}
	code, _, stderr := h.run()
	if code != 130 || len(h.w.Runner.Attached()) != 0 {
		t.Errorf("code %d ran %v\n%s", code, h.w.Runner.Attached(), stderr)
	}
	select {
	case c := <-h.exited:
		t.Errorf("exited %d at the first signal", c)
	default:
	}
}

// A second Ctrl-C while nothing is held exits at once.
func TestSecondSignalExits(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.onAsk = func(ctx gocontext.Context) error {
		h.sigs <- os.Interrupt
		<-ctx.Done()
		h.sigs <- os.Interrupt
		select {
		case c := <-h.exited:
			h.exited <- c
		case <-time.After(5 * time.Second):
			t.Error("second signal did not exit")
		}
		return ctx.Err()
	}
	h.run()
	if c := <-h.exited; c != 130 {
		t.Errorf("exit %d", c)
	}
}

// Two signals while an installer runs: the installer is waited for (held),
// envmgr does not exit, nothing more starts, 130.
func TestSignalsDuringInstallerAreHeld(t *testing.T) {
	h := newHarness(t, gt.Machine(t, "macos-arm64"))
	h.answers = []bool{true}
	first := true
	var stderrSeen string
	h.w.Runner.OnAttach = func(proc.Spec) {
		if !first {
			return
		}
		first = false
		h.sigs <- os.Interrupt
		h.sigs <- os.Interrupt
		time.Sleep(200 * time.Millisecond) // let the handler see both
	}
	code, _, stderr := h.run()
	stderrSeen = stderr
	if code != 130 {
		t.Errorf("code %d\n%s", code, stderrSeen)
	}
	if n := len(h.w.Runner.Attached()); n != 1 {
		t.Errorf("%d installers ran", n)
	}
	select {
	case c := <-h.exited:
		t.Errorf("exited %d while an installer was held", c)
	default:
	}
	if !strings.Contains(stderrSeen, "must not be interrupted") {
		t.Errorf("no waiting message:\n%s", stderrSeen)
	}
}

// An elevated Windows terminal: winget runs only after the extra question.
func TestElevatedQuestion(t *testing.T) {
	fx := gt.Machine(t, "windows-winget")
	fx.Machine.Privilege.Elevated = true
	h := newHarness(t, fx)
	h.answers = []bool{false}
	code, _, stderr := h.run()
	if code != 3 || len(h.asked) != 1 || !strings.Contains(h.asked[0], "elevated") || len(h.w.Runner.Queries()) != 0 {
		t.Errorf("no: code %d asked %v queries %v\n%s", code, h.asked, h.w.Runner.Queries(), stderr)
	}
	h.asked = nil
	h.answers = []bool{true, true}
	code, _, stderr = h.run()
	if len(h.asked) != 2 || len(h.w.Runner.Attached()) != 2 || !strings.Contains(stderr, "runs as administrator") {
		t.Errorf("yes: code %d asked %v ran %v\n%s", code, h.asked, h.w.Runner.Attached(), stderr)
	}
	// --yes never asks it: it needs the flag.
	h2 := newHarness(t, fx)
	h2.terminal = false
	if code, _, _ := h2.run("--yes"); code != 3 || len(h2.asked) != 0 || len(h2.w.Runner.Attached()) != 0 {
		t.Errorf("--yes elevated: %d %v", code, h2.asked)
	}
	if code, _, _ := h2.run("--yes", "--allow-elevated"); code != 3 || len(h2.w.Runner.Attached()) != 2 {
		t.Errorf("--yes --allow-elevated: %d %v", code, h2.w.Runner.Attached())
	}
}
