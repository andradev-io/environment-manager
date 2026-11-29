package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

// The install action of the Secrets tab (phase 5, work package F), tested
// with a fake secretcheck.Installer. No package manager, sudo, gopass or gpg
// ever runs: the only child process is this test binary (TestExecChildHelper).

// fakeInstaller records its calls. planFn may block (a slow or stubborn
// installer); cmdFn builds the command (default: a command that is never run
// because the harness captures tea.Exec).
type fakeInstaller struct {
	mu       sync.Mutex
	plan     secretcheck.InstallPlan
	planErr  error
	planFn   func(ctx context.Context) (secretcheck.InstallPlan, error)
	cmdFn    func() (*exec.Cmd, error)
	plans    int
	commands int
	inFlight int
	maxIn    int
	// plansAtCommand is the number of Plan calls when Command was called.
	plansAtCommand []int
}

var _ secretcheck.Installer = (*fakeInstaller)(nil)

func (f *fakeInstaller) Plan(ctx context.Context) (secretcheck.InstallPlan, error) {
	f.mu.Lock()
	f.plans++
	f.inFlight++
	f.maxIn = max(f.maxIn, f.inFlight)
	fn, p, err := f.planFn, f.plan, f.planErr
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()
	if fn != nil {
		return fn(ctx)
	}
	return p, err
}

func (f *fakeInstaller) Command(context.Context) (*exec.Cmd, error) {
	f.mu.Lock()
	f.commands++
	f.plansAtCommand = append(f.plansAtCommand, f.plans)
	fn := f.cmdFn
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return exec.Command("never-run-envmgr", "secrets", "install", "--expect-plan", "x"), nil
}

func (f *fakeInstaller) counts() (plans, commands, maxIn int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.plans, f.commands, f.maxIn
}

func (f *fakeInstaller) set(fn func(f *fakeInstaller)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func longPlan(n int) secretcheck.InstallPlan {
	p := secretcheck.InstallPlan{Elevated: true}
	for i := 1; i <= n; i++ {
		p.Lines = append(p.Lines, fmt.Sprintf("sudo -- /usr/bin/dnf install -y pkg%02d", i))
	}
	return p
}

// installTab: gopass is missing, the installer is set, a terminal file is
// there and tea.Exec is captured. The Secrets tab is open at 120x30.
func installTab(t *testing.T, inst *fakeInstaller) (*harness, *fakeChecker, *os.File, *[]*terminalCommand) {
	t.Helper()
	c := missingChecker()
	h := secretsTab(t, c)
	h.app.env.installer = inst
	term, err := os.CreateTemp(t.TempDir(), "term")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	h.app.env.terminal = term
	var ran []*terminalCommand
	h.app.env.exec = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
		ran = append(ran, c.(*terminalCommand))
		return nil
	}
	h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.keys("tab")
	return h, c, term, &ran
}

func TestInstallOfferedOnlyWhenGopassIsMissing(t *testing.T) {
	// No installer: no offer, i does nothing.
	h := secretsTab(t, missingChecker())
	h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.keys("tab", "i")
	s := h.secretsScreen()
	if v := h.view(); strings.Contains(v, "press i") || strings.Contains(v, "i install gopass") || s.mode != secretsNormal || s.status != "" {
		t.Fatalf("offered without an installer (mode %v status %q):\n%s", s.mode, s.status, v)
	}

	// Missing gopass with an installer: offered in the header and help bar.
	inst := &fakeInstaller{plan: longPlan(2)}
	h, _, _, _ = installTab(t, inst)
	v := h.view()
	if !strings.Contains(v, "or press i to install it from here") || !strings.Contains(v, "i install gopass") {
		t.Fatalf("no offer:\n%s", v)
	}
	h.keys("?")
	if !strings.Contains(h.view(), "install gopass when it is missing") {
		t.Fatalf("full help:\n%s", h.view())
	}

	// Any other state: no offer, i refused with the reason, no Plan.
	cases := []struct {
		name string
		c    *fakeChecker
		want string
	}{
		{"ready", readyChecker("work/api"), "gopass is already installed"},
		{"no store", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.17.4"}, probeErr: secrets.ErrNoStore}, "gopass is already installed"},
		{"too old", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.12.0"}, probeErr: secrets.ErrVersion}, "only when it is missing: "},
		{"unknown version", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass"}, probeErr: secrets.ErrVersion}, "only when it is missing: "},
		{"failed", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.17.4"}, probeErr: errors.New("ls broke")}, "only when it is missing: "},
	}
	for _, tc := range cases {
		inst := &fakeInstaller{plan: longPlan(2)}
		h, _, _, _ := installTab(t, inst)
		h.secretsScreen().env.checker.Gopass = tc.c
		h.keys("c")
		if v := h.view(); strings.Contains(v, "press i") || strings.Contains(v, "i install gopass") {
			t.Fatalf("%s: offered:\n%s", tc.name, v)
		}
		h.keys("i")
		msg, isErr := h.secretsScreen().Status()
		if plans, _, _ := inst.counts(); plans != 0 || !isErr || !strings.Contains(msg, tc.want) {
			t.Fatalf("%s: plans %d status %q", tc.name, plans, msg)
		}
	}

	// Not checked yet, or a check running: refused.
	inst = &fakeInstaller{plan: longPlan(2)}
	h, c, _, _ := installTab(t, inst)
	block := make(chan struct{})
	defer close(block)
	c.set(func(f *fakeChecker) {
		f.probe = func(ctx context.Context) (secrets.StoreInfo, error) {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return secrets.StoreInfo{}, ctx.Err()
		}
	})
	h.hold = true
	h.keys("c")
	h.keys("i")
	if msg, _ := h.secretsScreen().Status(); !strings.Contains(msg, "wait for the check") {
		t.Fatalf("status %q", msg)
	}
	h.keys("esc")
	h.hold = false
	if plans, _, _ := inst.counts(); plans != 0 {
		t.Fatalf("plans %d", plans)
	}

	// No terminal to hand over: refused before any Plan.
	inst = &fakeInstaller{plan: longPlan(2)}
	h, _, _, _ = installTab(t, inst)
	h.app.env.terminal = nil
	h.keys("i")
	if msg, _ := h.secretsScreen().Status(); !strings.Contains(msg, "envmgr secrets install") {
		t.Fatalf("status %q", msg)
	}
	if plans, _, _ := inst.counts(); plans != 0 {
		t.Fatalf("plans %d", plans)
	}
}

func TestInstallReviewShowsEveryLineAndDefaultsToNo(t *testing.T) {
	p := longPlan(40)
	p.Lines[5] = "winget install --id evil \x1b[2J\x1b]0;pwned\x07 \u202e"
	inst := &fakeInstaller{plan: p}
	h, _, term, ran := installTab(t, inst)
	h.keys("i")
	s := h.secretsScreen()
	if s.mode != secretsInstallReview || !s.Capturing() {
		t.Fatalf("mode %v", s.mode)
	}
	v := h.view()
	for _, want := range []string{"Install gopass", "ADMINISTRATOR RIGHTS", "pkg01", "n cancel", "y works once every command was on screen", "of 4"} {
		if !strings.Contains(v, want) {
			t.Fatalf("%q missing:\n%s", want, v)
		}
	}
	if strings.Contains(v, "pkg40") {
		t.Fatalf("cut view did not scroll:\n%s", v)
	}
	// Every line can be reached by scrolling, escaped.
	seen := map[string]bool{}
	for range 60 {
		v := h.view()
		if strings.ContainsAny(v, "\x1b\x07\u202e") {
			t.Fatalf("raw control drawn: %q", v)
		}
		for _, l := range strings.Split(v, "\n") {
			seen[strings.TrimSpace(l)] = true
		}
		h.keys("j")
	}
	for i, l := range p.Lines {
		if !seen[printable(l)] {
			t.Fatalf("line %d %q never shown", i, printable(l))
		}
	}
	if !seen[printable(p.Lines[5])] || !strings.Contains(printable(p.Lines[5]), `\x1b[2J`) {
		t.Fatal("hostile line not escaped")
	}
	h.keys("g")
	if !strings.Contains(h.view(), "pkg01") {
		t.Fatal("g did not go back to the top")
	}
	// Keys that are not y: nothing runs. tab and q do not leave.
	h.keys("tab", "i", "x")
	if h.app.active != 1 || h.quit || s.mode != secretsInstallReview {
		t.Fatalf("active %d quit %v mode %v", h.app.active, h.quit, s.mode)
	}
	h.keys("enter")
	if msg, _ := s.Status(); s.mode != secretsNormal || msg != "nothing was installed" || len(*ran) != 0 {
		t.Fatalf("mode %v status %q ran %d", s.mode, msg, len(*ran))
	}
	for _, k := range []string{"n", "esc", "q"} {
		h.keys("i", k)
		if len(*ran) != 0 || s.mode != secretsNormal || h.quit {
			t.Fatalf("%s: ran %d mode %v quit %v", k, len(*ran), s.mode, h.quit)
		}
	}
	// y runs the command on the terminal, never on stdout.
	h.keys("i")
	reviewAll(t, h)
	h.keys("y")
	plans, commands, maxIn := inst.counts()
	if len(*ran) != 1 || commands != 1 || maxIn != 1 || plans != 5 {
		t.Fatalf("ran %d commands %d maxIn %d plans %d", len(*ran), commands, maxIn, plans)
	}
	tc := (*ran)[0]
	if tc.cmd.Stdout != term || tc.cmd.Stderr != term || tc.cmd.Stdin != nil || tc.name != "gopass install" {
		t.Fatalf("streams: %v %v %v name %q", tc.cmd.Stdout, tc.cmd.Stderr, tc.cmd.Stdin, tc.name)
	}
	if intro := strings.Join(tc.intro, " "); !strings.Contains(intro, "administrator rights") {
		t.Fatalf("intro %q", intro)
	}
	if s.mode != secretsNormal || s.inst.plan.Lines != nil {
		t.Fatal("the plan stayed after the run started")
	}
}

func TestInstallCommandReadingStdinIsReset(t *testing.T) {
	inst := &fakeInstaller{plan: longPlan(1), cmdFn: func() (*exec.Cmd, error) {
		c := exec.Command("never-run")
		c.Stdin, c.Stdout = os.Stdin, os.Stdout
		return c, nil
	}}
	h, _, term, ran := installTab(t, inst)
	h.keys("i")
	reviewAll(t, h)
	h.keys("y")
	if len(*ran) != 1 || (*ran)[0].cmd.Stdout != term || (*ran)[0].cmd.Stdin != nil {
		t.Fatalf("ran %v", *ran)
	}
}

func TestInstallManualOffersNoRun(t *testing.T) {
	inst := &fakeInstaller{plan: secretcheck.InstallPlan{Manual: true, Lines: []string{
		"gopass has no package for this system.", "Download the release .deb from https://github.com/gopasspw/gopass/releases",
	}}}
	h, _, _, ran := installTab(t, inst)
	h.keys("i")
	v := h.view()
	for _, want := range []string{"Install gopass: instructions", "nothing it may run here", "release .deb", "esc close"} {
		if !strings.Contains(v, want) {
			t.Fatalf("%q missing:\n%s", want, v)
		}
	}
	if strings.Contains(v, "y install   n") || strings.Contains(v, "ADMINISTRATOR") {
		t.Fatalf("run offered:\n%s", v)
	}
	h.keys("y")
	s := h.secretsScreen()
	if msg, isErr := s.Status(); !isErr || !strings.Contains(msg, "instructions only") || len(*ran) != 0 || s.mode != secretsInstallReview {
		t.Fatalf("status %q ran %d mode %v", msg, len(*ran), s.mode)
	}
	h.keys("esc")
	if _, commands, _ := inst.counts(); commands != 0 || s.mode != secretsNormal {
		t.Fatalf("commands %d mode %v", commands, s.mode)
	}
	// A plan with nothing to run: no run either.
	inst.set(func(f *fakeInstaller) { f.plan = secretcheck.InstallPlan{} })
	h.keys("i")
	if v := h.view(); !strings.Contains(v, "nothing to install") || strings.Contains(v, "y install") {
		t.Fatalf("empty plan:\n%s", v)
	}
	h.keys("y", "esc")
	if len(*ran) != 0 {
		t.Fatal("empty plan ran")
	}
}

// A Plan that ignores its context: esc leaves at once, but no second Plan
// starts until the first has returned, and its late result is dropped.
func TestInstallPlanIsCancellableAndNeverOverlaps(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	inst := &fakeInstaller{planFn: func(ctx context.Context) (secretcheck.InstallPlan, error) {
		started <- struct{}{}
		<-release // stubborn: ignores ctx
		return longPlan(3), nil
	}}
	h, _, _, ran := installTab(t, inst)
	h.hold = true
	h.keys("i")
	s := h.secretsScreen()
	if s.mode != secretsInstallPlanning || !s.Capturing() {
		t.Fatalf("mode %v", s.mode)
	}
	msgs := h.runHeld()
	waitSignal(t, started, "the plan")
	if msg, _ := s.Status(); !strings.Contains(msg, "planning the gopass install") || !strings.Contains(msg, "esc cancels") {
		t.Fatalf("status %q", msg)
	}
	if v := h.view(); !strings.Contains(v, "nothing is installed yet") {
		t.Fatalf("view:\n%s", v)
	}
	// Pressing i again, leaving the tab, q, c: captured, nothing new starts.
	h.keys("i", "i", "tab", "q", "c", "y")
	if plans, _, _ := inst.counts(); plans != 1 || h.app.active != 1 || h.quit || len(h.held) != 0 || s.mode != secretsInstallPlanning {
		t.Fatalf("plans %d active %d quit %v held %d mode %v", plans, h.app.active, h.quit, len(h.held), s.mode)
	}
	h.keys("esc", "esc")
	if h.quit || s.mode != secretsNormal || s.status != "install planning cancelled; nothing was installed" {
		t.Fatalf("quit %v mode %v status %q", h.quit, s.mode, s.status)
	}
	// The first call has not returned: i is refused.
	h.keys("i")
	if plans, _, _ := inst.counts(); plans != 1 || !strings.Contains(s.status, "still stopping") || len(h.held) != 0 {
		t.Fatalf("plans %d status %q held %d", plans, s.status, len(h.held))
	}
	close(release)
	h.hold = false
	h.send(recvMsg(t, msgs, "the late plan"))
	if s.mode != secretsNormal || len(*ran) != 0 {
		t.Fatalf("late plan used: mode %v", s.mode)
	}
	// Returned: a new Plan may start, and it is the one reviewed.
	inst.set(func(f *fakeInstaller) {
		f.planFn = nil
		f.plan = secretcheck.InstallPlan{Lines: []string{"winget install --id gopass.gopass"}}
	})
	h.keys("i")
	if plans, _, maxIn := inst.counts(); plans != 2 || maxIn != 1 || s.mode != secretsInstallReview || !strings.Contains(h.view(), "gopass.gopass") {
		t.Fatalf("plans %d maxIn %d mode %v\n%s", plans, maxIn, s.mode, h.view())
	}
	if strings.Contains(h.view(), "dnf") {
		t.Fatal("the stale plan was shown")
	}
	h.keys("y")
	if inst.plansAtCommand[0] != 2 || len(*ran) != 1 {
		t.Fatalf("command after plan %v ran %d", inst.plansAtCommand, len(*ran))
	}
}

// Quitting during Plan cancels it; Shutdown waits for it.
func TestInstallQuitDuringPlan(t *testing.T) {
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	inst := &fakeInstaller{planFn: func(ctx context.Context) (secretcheck.InstallPlan, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return secretcheck.InstallPlan{}, ctx.Err()
	}}
	h, _, _, ran := installTab(t, inst)
	h.hold = true
	h.keys("i")
	_ = h.runHeld()
	waitSignal(t, started, "the plan")
	h.hold = false
	h.keys("ctrl+c")
	if !h.quit {
		t.Fatal("ctrl+c did not quit")
	}
	waitSignal(t, stopped, "the plan to stop")
	if err := h.app.Shutdown(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if _, commands, _ := inst.counts(); commands != 0 || len(*ran) != 0 {
		t.Fatal("ran after quit")
	}
}

func TestInstallPlanAndCommandErrors(t *testing.T) {
	inst := &fakeInstaller{planErr: errors.New("winget broke \x1b[2J")}
	h, _, _, ran := installTab(t, inst)
	h.keys("i")
	s := h.secretsScreen()
	msg, isErr := s.Status()
	if !isErr || msg != `cannot plan the gopass install: winget broke \x1b[2J` || s.mode != secretsNormal {
		t.Fatalf("status %q mode %v", msg, s.mode)
	}
	// A cancelled context from Plan reads as a cancel, not a failure.
	inst.set(func(f *fakeInstaller) { f.planErr = fmt.Errorf("query: %w", context.Canceled) })
	h.keys("i")
	if msg, isErr := s.Status(); isErr || !strings.Contains(msg, "cancelled") {
		t.Fatalf("status %q", msg)
	}
	// Command fails: nothing runs.
	inst.set(func(f *fakeInstaller) {
		f.planErr, f.plan = nil, longPlan(1)
		f.cmdFn = func() (*exec.Cmd, error) { return nil, errors.New("Plan was not called") }
	})
	h.keys("i")
	reviewAll(t, h)
	h.keys("y")
	if msg, isErr := s.Status(); !isErr || msg != "nothing was installed: Plan was not called" || len(*ran) != 0 || s.mode != secretsNormal {
		t.Fatalf("status %q ran %d", msg, len(*ran))
	}
	inst.set(func(f *fakeInstaller) { f.cmdFn = func() (*exec.Cmd, error) { return nil, nil } })
	h.keys("i")
	reviewAll(t, h)
	h.keys("y")
	if msg, _ := s.Status(); !strings.Contains(msg, "gave no command") || len(*ran) != 0 {
		t.Fatalf("status %q", msg)
	}
	// The terminal went away between the plan and y.
	inst.set(func(f *fakeInstaller) { f.cmdFn = nil })
	h.keys("i")
	reviewAll(t, h)
	h.app.env.terminal = nil
	h.keys("y")
	if msg, _ := s.Status(); !strings.Contains(msg, "nothing was installed: the install needs the terminal") || len(*ran) != 0 {
		t.Fatalf("status %q", msg)
	}
}

// The child runs for real (this test binary) through the exec.go wrapper:
// its output reaches the terminal file, envmgr's stdout stays empty, and its
// exit code becomes the status; gopass is checked again after each run.
func TestInstallExitCodesAndStdoutStaysEmpty(t *testing.T) {
	cases := []struct {
		child  string
		status string
		isErr  bool
	}{
		{"0", "gopass install finished; checking again", false},
		{"3", "not finished: follow the instructions; checking again", false},
		{"2", "nothing was installed (the plan changed or was refused); press i to review again", true},
		{"130", "gopass install was interrupted; checking again", true},
		{"interrupted", "gopass install was interrupted; checking again", true},
		{"1", "gopass install failed (exit code 1); checking again", true},
		{"7", "gopass install failed (exit code 7); checking again", true},
	}
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	realStdout := os.Stdout
	os.Stdout = stdout
	defer func() { os.Stdout = realStdout }()

	for _, tc := range cases {
		t.Run(tc.child, func(t *testing.T) {
			inst := &fakeInstaller{plan: longPlan(2), cmdFn: func() (*exec.Cmd, error) {
				cmd := exec.Command(os.Args[0], "-test.run=^TestExecChildHelper$")
				cmd.Env = append(os.Environ(), "ENVMGR_TUI_EXEC_CHILD="+tc.child)
				return cmd, nil
			}}
			h, c, term, _ := installTab(t, inst)
			// tea.Exec, done synchronously: Bubble Tea's input (Enter typed
			// ahead), its output and stderr; then the callback's message.
			h.app.env.exec = func(ec tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
				return func() tea.Msg {
					in, keys, err := os.Pipe()
					if err != nil {
						return fn(err)
					}
					defer in.Close()
					keys.Write([]byte("\n"))
					keys.Close()
					ec.SetStdin(in)
					ec.SetStdout(os.Stdout)
					ec.SetStderr(os.Stderr)
					return fn(ec.Run())
				}
			}
			before, _ := c.counts()
			h.keys("i")
			reviewAll(t, h)
			h.keys("y")
			s := h.secretsScreen()
			msg, isErr := s.Status()
			if msg != tc.status || isErr != tc.isErr {
				t.Fatalf("status %q err=%v, want %q err=%v", msg, isErr, tc.status, tc.isErr)
			}
			if after, _ := c.counts(); after != before+1 {
				t.Fatal("gopass not checked again")
			}
			out := readTerm(t, term)
			if tc.child != "interrupted" && (!strings.Contains(out, "child-stdout") || !strings.Contains(out, "child-stderr")) {
				t.Fatalf("child output not on the terminal:\n%s", out)
			}
			if !strings.Contains(out, "envmgr: installing gopass as planned") || !strings.Contains(out, "press Enter") {
				t.Fatalf("terminal:\n%s", out)
			}
			// After exit 2 the user can review again.
			if tc.child == "2" {
				inst.set(func(f *fakeInstaller) { f.cmdFn = nil })
				h.keys("i")
				if s.mode != secretsInstallReview {
					t.Fatalf("i after exit 2: mode %v", s.mode)
				}
				h.keys("n")
			}
		})
	}
	os.Stdout = realStdout
	fi, err := stdout.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() != 0 {
		b, _ := os.ReadFile(stdout.Name())
		t.Fatalf("envmgr's stdout got %d bytes: %q", fi.Size(), b)
	}
}

func TestInstallOutcomeWithoutAnExitCode(t *testing.T) {
	msg, isErr := installOutcome(errors.New("exec: \"envmgr\": file not found \x1b[2J"))
	if !isErr || msg != `gopass install could not be run: exec: "envmgr": file not found \x1b[2J; checking again` {
		t.Fatalf("%q", msg)
	}
}

func TestInstallViewFitsAnySize(t *testing.T) {
	sizes := [][2]int{{120, 40}, {80, 24}, {60, 15}, {59, 14}, {40, 10}, {30, 8}, {24, 6}, {20, 5}, {10, 3}}
	plans := map[string]secretcheck.InstallPlan{
		"long":   longPlan(40),
		"wide":   {Lines: []string{strings.Repeat("x", 300) + " " + strings.Repeat("y", 50)}},
		"manual": {Manual: true, Lines: []string{"follow the gopass docs"}},
		"empty":  {},
	}
	for name, p := range plans {
		for _, sz := range sizes {
			for _, keys := range [][]string{{"i"}, {"i", "G"}, {"i", "j", "j", "j"}} {
				h, _, _, _ := installTab(t, &fakeInstaller{plan: p})
				h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				h.keys(keys...)
				checkFits(t, h.view(), sz[0], sz[1], name+strconv.Itoa(len(keys)))
			}
		}
	}
	// The planning wait.
	for _, sz := range sizes {
		h, _, _, _ := installTab(t, &fakeInstaller{plan: longPlan(1)})
		h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		h.hold = true
		h.keys("i")
		checkFits(t, h.view(), sz[0], sz[1], "planning")
	}
	// Resize during the review: the offset follows, the end stays reachable.
	h, _, _, _ := installTab(t, &fakeInstaller{plan: longPlan(40)})
	h.keys("i", "G")
	if !strings.Contains(h.view(), "pkg40") {
		t.Fatalf("G:\n%s", h.view())
	}
	h.app.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	v := h.view()
	if !strings.Contains(v, "pkg40") || !strings.Contains(v, "pkg01") {
		t.Fatalf("after growing:\n%s", v)
	}
	h.app.Update(tea.WindowSizeMsg{Width: 40, Height: 16})
	_ = h.view()
	h.keys("G")
	if v := h.view(); !strings.Contains(v, "pkg40") {
		t.Fatalf("after shrinking:\n%s", v)
	}
	checkFits(t, h.view(), 40, 16, "shrunk")
}
