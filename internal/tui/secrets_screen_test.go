package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// The Secrets tab (phase 2, E3). Store of newSecretsHarness: dev has API_KEY
// (work/api) and DB_USER (work/db field username); refs has ONLY (work/api).
// Rows are sorted by profile, then variable: dev API_KEY, dev DB_USER, refs
// ONLY.

func secretsTab(t *testing.T, c *fakeChecker) *harness {
	t.Helper()
	h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
	h.app.env.checker.Gopass = c
	return h
}

func (h *harness) secretsScreen() *secretsScreen { return h.app.screens[1].(*secretsScreen) }

func TestSecretsTabRunsGopassOnlyOnceOpened(t *testing.T) {
	c := readyChecker("work/api", "other")
	h := secretsTab(t, c)
	h.keys("j", "k", "l", "h")
	if probes, _ := c.counts(); probes != 0 {
		t.Fatalf("gopass ran %d times before the tab was opened", probes)
	}
	h.keys("tab")
	if probes, verifies := c.counts(); probes != 1 || verifies != 0 {
		t.Fatalf("probes %d verifies %d", probes, verifies)
	}
	v := h.view()
	for _, want := range []string{
		"gopass 1.17.4   /usr/bin/gopass", "store: ready, 2 secrets", "References (3, 1 problem)",
		"PROFILE", "LISTED", "TEST",
		"> dev", "API_KEY", "gopass work/api", "yes", "not tested",
		"gopass work/db field username", "MISSING",
	} {
		if !strings.Contains(v, want) {
			t.Fatalf("%q missing:\n%s", want, v)
		}
	}
	// Back and forth: no new check while the references are unchanged.
	h.keys("tab", "tab")
	if probes, _ := c.counts(); probes != 1 {
		t.Fatalf("probes %d", probes)
	}
	// A reference added meanwhile: shown after the next switch.
	if err := h.store.SetSecret("refs", "NEW", gopassRef("work/new", "")); err != nil {
		t.Fatal(err)
	}
	h.keys("tab", "tab")
	if probes, _ := c.counts(); probes != 2 || !strings.Contains(h.view(), "NEW") {
		t.Fatalf("probes %d\n%s", probes, h.view())
	}
	// c checks again.
	h.keys("c")
	if probes, _ := c.counts(); probes != 3 {
		t.Fatalf("probes %d", probes)
	}
}

func TestSecretsTestOneNeverPromptsInTheCleanEnvironment(t *testing.T) {
	c := readyChecker("work/api", "work/db")
	h := secretsTab(t, c)
	h.app.env.checker.Environ = []string{"ENVMGR_PROFILE=evil", "ENVMGR_VARS=PATH", "ENVMGR_PREV_PATH=/usr/bin", "PATH=/evil/bin"}
	h.keys("tab", "t")
	_, verifies := c.counts()
	if verifies != 1 || len(c.verifies[0]) != 1 || c.verifies[0][0].ID != "API_KEY" || c.verifies[0][0].Ref != tuiAPIRef {
		t.Fatalf("verifies %v", c.verifies)
	}
	opts := c.vopts[0]
	if opts.Mode != secrets.NeverPrompt || !slices.Contains(opts.Env, "PATH=/usr/bin") || slices.Contains(opts.Env, "PATH=/evil/bin") {
		t.Fatalf("mode %v env %v", opts.Mode, opts.Env)
	}
	if msg, isErr := h.app.screens[1].Status(); isErr || msg != `API_KEY of "dev": ok` {
		t.Fatalf("status %q err=%v", msg, isErr)
	}
	if r := h.secretsScreen().report.References[0]; testState(r) != "ok" {
		t.Fatalf("state %q", testState(r))
	}
	// The check of the status ran in the clean environment too.
	if p := c.probes[0]; !slices.Contains(p.Env, "PATH=/usr/bin") {
		t.Fatalf("probe env %v", p.Env)
	}
}

func TestSecretsTestStates(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&secrets.RefError{Var: "API_KEY", Ref: tuiAPIRef, Cause: secrets.ErrDecrypt}, "locked"},
		{&secrets.RefError{Var: "API_KEY", Ref: tuiAPIRef, Cause: secrets.ErrFieldNotFound}, "no field"},
		{&secrets.RefError{Var: "API_KEY", Ref: tuiAPIRef, Cause: secrets.ErrTimeout}, "failed"},
		{&secrets.RefError{Var: "API_KEY", Ref: tuiAPIRef, Cause: secrets.ErrBatchBudget}, "not tested"},
	}
	for _, tc := range cases {
		c := readyChecker("work/api", "work/db")
		c.verify = func(_ context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error) {
			return []secrets.VerifyResult{{ID: refs[0].ID, Err: tc.err}}, nil
		}
		h := secretsTab(t, c)
		h.keys("tab", "t")
		s := h.secretsScreen()
		if got := testState(s.report.References[0]); got != tc.want {
			t.Fatalf("%v: state %q want %q", tc.err, got, tc.want)
		}
		if !strings.Contains(h.view(), tc.want) {
			t.Fatalf("%q not shown:\n%s", tc.want, h.view())
		}
	}
	// Missing path: nothing to test, no gopass run.
	c := readyChecker("work/api")
	h := secretsTab(t, c)
	h.keys("tab", "j", "t")
	if _, verifies := c.counts(); verifies != 0 {
		t.Fatalf("verifies %d", verifies)
	}
	if msg, isErr := h.app.screens[1].Status(); !isErr || !strings.Contains(msg, "DB_USER is not in gopass") {
		t.Fatalf("status %q", msg)
	}
}

func TestSecretsTestAll(t *testing.T) {
	c := readyChecker("work/api")
	c.verify = func(_ context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error) {
		out := []secrets.VerifyResult{{ID: refs[0].ID}}
		for _, r := range refs[1:] {
			out = append(out, secrets.VerifyResult{ID: r.ID, Err: &secrets.RefError{Var: r.ID, Ref: r.Ref, Cause: secrets.ErrBatchBudget}})
		}
		return out, nil
	}
	h := secretsTab(t, c)
	h.keys("tab", "T")
	if _, verifies := c.counts(); verifies != 1 || len(c.verifies[0]) != 2 {
		t.Fatalf("verifies %v (one batch of the listed references)", c.verifies)
	}
	s := h.secretsScreen()
	got := []string{testState(s.report.References[0]), testState(s.report.References[1]), testState(s.report.References[2])}
	if !slices.Equal(got, []string{"ok", "-", "not tested"}) {
		t.Fatalf("states %v", got)
	}
	if msg, _ := s.Status(); msg != "tested all references: 1 ok, 1 not tested, 1 missing" {
		t.Fatalf("status %q", msg)
	}
}

// A test captures the keys; esc cancels it and stops the read, a late result
// is dropped, and esc again does not quit.
func TestSecretsTestIsCancellable(t *testing.T) {
	started, returned := make(chan struct{}, 1), make(chan struct{}, 1)
	c := readyChecker("work/api", "work/db")
	c.verify = func(ctx context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		returned <- struct{}{}
		return nil, ctx.Err()
	}
	h := secretsTab(t, c)
	h.keys("tab")
	h.hold = true
	h.keys("t")
	s := h.secretsScreen()
	if s.mode != secretsTesting || !s.Capturing() {
		t.Fatalf("mode %v", s.mode)
	}
	msgs := h.runHeld()
	waitSignal(t, started, "the read")
	if msg, _ := s.Status(); !strings.Contains(msg, `testing API_KEY of "dev" without prompting`) || !strings.Contains(msg, "esc cancels") {
		t.Fatalf("status %q", msg)
	}
	h.keys("tab", "c", "T", "q", "s")
	if h.app.active != 1 || h.quit || len(h.held) != 0 || s.mode != secretsTesting {
		t.Fatalf("keys not captured: active %d quit %v held %d", h.app.active, h.quit, len(h.held))
	}
	h.keys("esc", "esc")
	if h.quit || s.mode != secretsNormal || s.status != "test cancelled; gopass was stopped" {
		t.Fatalf("quit %v mode %v status %q", h.quit, s.mode, s.status)
	}
	waitSignal(t, returned, "the read to stop")
	h.hold = false
	h.send(recvMsg(t, msgs, "the work function"))
	if testState(s.report.References[0]) != "not tested" {
		t.Fatalf("late result used: %q", testState(s.report.References[0]))
	}
	if n := h.app.env.jobs.running(); n != 0 {
		t.Fatalf("%d jobs running", n)
	}
}

// A check leaves the keys free: tabs switch, its result still arrives, and
// esc cancels it instead of quitting.
func TestSecretsCheckRunsInTheBackground(t *testing.T) {
	release := make(chan struct{})
	c := readyChecker("work/api", "work/db")
	c.probe = func(ctx context.Context) (secrets.StoreInfo, error) {
		select {
		case <-release:
			return secrets.StoreInfo{Executable: "/usr/bin/gopass", Version: "1.17.4", Paths: []string{"work/api", "work/db"}}, nil
		case <-ctx.Done():
			return secrets.StoreInfo{}, ctx.Err()
		}
	}
	h := secretsTab(t, c)
	h.hold = true
	h.keys("tab")
	s := h.secretsScreen()
	if s.Capturing() || s.check == nil {
		t.Fatalf("capturing %v check %v", s.Capturing(), s.check)
	}
	if v := h.view(); !strings.Contains(v, "gopass: checking...") || !strings.Contains(v, "esc cancel check") {
		t.Fatalf("view:\n%s", v)
	}
	msgs := h.runHeld()
	h.keys("tab") // back to Profiles while the check runs
	if h.app.active != 0 {
		t.Fatal("tab did not switch during a check")
	}
	close(release)
	h.hold = false
	h.send(recvMsg(t, msgs, "the check"))
	if !s.checked || s.report.Status.Secrets != 2 {
		t.Fatalf("result lost after a tab switch: checked %v", s.checked)
	}

	// esc cancels a running check and stays.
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
	h.keys("tab")
	h.hold = true
	h.keys("c")
	msgs = h.runHeld()
	h.keys("esc", "esc")
	if h.quit || s.check != nil || s.status != "the check was cancelled" {
		t.Fatalf("quit %v check %v status %q", h.quit, s.check, s.status)
	}
	h.hold = false
	h.send(recvMsg(t, msgs, "the cancelled check"))
	if s.report.Status.Secrets != 2 {
		t.Fatal("a cancelled check replaced the table")
	}
}

func TestSecretsEmptyStatesAndHints(t *testing.T) {
	cases := []struct {
		name string
		c    *fakeChecker
		want []string
	}{
		{"not installed", missingChecker(), []string{"gopass: not installed", "install gopass 1.17.0 or newer", `on Debian and Ubuntu the distro package "gopass" is a different tool`}},
		{"too old", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.12.0"}, probeErr: secrets.ErrVersion}, []string{"gopass 1.12.0: too old", "update it to 1.17.0"}},
		{"unknown version", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass"}, probeErr: secrets.ErrVersion}, []string{"unknown version", "unrelated program"}},
		{"no store", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.17.4"}, probeErr: secrets.ErrNoStore}, []string{"store: none", "press s to run it from here", "s set up store"}},
		{"listing failed", &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.17.4"}, probeErr: errors.New("ls broke \x1b[2J")}, []string{"could not check gopass: ls broke \\x1b[2J"}},
	}
	for _, tc := range cases {
		h := secretsTab(t, tc.c)
		h.app.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
		h.keys("tab")
		v := h.view()
		for _, want := range tc.want {
			if !strings.Contains(v, want) {
				t.Fatalf("%s: %q missing:\n%s", tc.name, want, v)
			}
		}
		if strings.Contains(v, "\x1b") {
			t.Fatalf("%s: raw escape drawn", tc.name)
		}
		// References are still listed, listing unknown.
		if !strings.Contains(v, "API_KEY") || !strings.Contains(v, "?") {
			t.Fatalf("%s: references hidden:\n%s", tc.name, v)
		}
		h.keys("t")
		if _, verifies := tc.c.counts(); verifies != 0 {
			t.Fatalf("%s: tested although gopass is not ready", tc.name)
		}
	}
	// No references at all.
	h := newHarness(t, setupOpts{profiles: map[string]map[string]string{"plain": {"A": "1"}}})
	h.app.env.checker.Gopass = readyChecker("x")
	h.keys("tab")
	if v := h.view(); !strings.Contains(v, "no references; press tab, then s on a variable") {
		t.Fatalf("empty state:\n%s", v)
	}
}

func TestSecretsBrokenProfilesAndHostileText(t *testing.T) {
	c := readyChecker("work/api", "work/db")
	c.info.Version = "1.17.4\x1b]0;pwned\x07"
	h := secretsTab(t, c)
	dir := filepath.Join(h.store.Dir, "profiles")
	if err := os.WriteFile(filepath.Join(dir, "old.json"), []byte(`{"vars":{"!requires-secrets":""}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	h.keys("tab")
	v := h.view()
	if !strings.Contains(v, "old: cannot read profile (") || strings.Contains(v, "\x1b") || strings.Contains(v, "\x07") || !strings.Contains(v, `\x1b]0;pwned\x07`) {
		t.Fatalf("view:\n%q", v)
	}
	if !strings.Contains(v, "References (3, 1 problem)") {
		t.Fatalf("count:\n%s", v)
	}
	h.keys("G", "enter")
	s := h.secretsScreen()
	if s.mode != secretsDetails || !strings.Contains(h.view(), "envmgr profile show old") {
		t.Fatalf("details:\n%s", h.view())
	}
	h.keys("esc", "t")
	if msg, _ := s.Status(); !strings.Contains(msg, "cannot be read") {
		t.Fatalf("status %q", msg)
	}
}

func TestSecretsDetails(t *testing.T) {
	c := readyChecker("work/api")
	c.verify = func(_ context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error) {
		return []secrets.VerifyResult{{ID: refs[0].ID, Err: &secrets.RefError{Var: refs[0].ID, Ref: refs[0].Ref, Cause: secrets.ErrDecrypt}}}, nil
	}
	h := secretsTab(t, c)
	h.app.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	h.keys("tab", "j", "enter") // DB_USER: missing
	v := h.view()
	if !strings.Contains(v, `DB_USER in "dev"`) || !strings.Contains(v, "listed in gopass: no") || !strings.Contains(v, "envmgr secrets ref dev DB_USER <path>") {
		t.Fatalf("missing details:\n%s", v)
	}
	h.keys("c")
	if len(h.copied) != 1 || h.copied[0] != "envmgr secrets ref dev DB_USER <path>" {
		t.Fatalf("copied %v", h.copied)
	}
	h.keys("k", "t", "enter") // API_KEY: locked
	v = h.view()
	if !strings.Contains(v, "test: locked") || !strings.Contains(v, "envmgr secrets check dev --decrypt") {
		t.Fatalf("locked details:\n%s", v)
	}
	assertNoSecretShown(t, v)
}

func TestSecretsCmdShellNote(t *testing.T) {
	h := newSecretsHarness(t, shell.Cmd, false, &tuiProvider{})
	h.app.env.checker.Gopass = readyChecker("work/api")
	h.app.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	h.keys("tab")
	if v := h.view(); !strings.Contains(v, "cmd cannot activate profiles with references") {
		t.Fatalf("no cmd note:\n%s", v)
	}
}

// setupHarness: gopass has no store; a fake gopass executable is on the PATH
// of the checker's environment (never started: tea.Exec is captured).
func setupHarness(t *testing.T) (*harness, *fakeChecker, *os.File, *[]*terminalCommand) {
	t.Helper()
	c := &fakeChecker{info: secrets.StoreInfo{Executable: "/bin/gopass", Version: "1.17.4"}, probeErr: secrets.ErrNoStore}
	h := secretsTab(t, c)
	// An executable file named gopass: SetupCommand finds it; it is never run.
	bin := t.TempDir()
	name := "gopass"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("never run"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.app.env.checker.Environ = []string{"PATH=" + bin, "GOPASS_DEBUG=true"}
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

func TestSetupRunsGopassSetupOnTheTerminal(t *testing.T) {
	h, c, term, ran := setupHarness(t)
	h.keys("s")
	if v := h.view(); !strings.Contains(v, "envmgr does not copy or upload your private key") || !strings.Contains(v, `runs "gopass setup"`) {
		t.Fatalf("dialog:\n%s", v)
	}
	h.keys("n")
	if len(*ran) != 1 {
		t.Fatalf("ran %d", len(*ran))
	}
	tc := (*ran)[0]
	if got := tc.cmd.Args[1:]; !slices.Equal(got, []string{"setup"}) || tc.name != "gopass setup" {
		t.Fatalf("args %v name %q", got, tc.name)
	}
	if tc.cmd.Stdout != term || tc.cmd.Stderr != term || tc.cmd.Stdin != nil {
		t.Fatalf("streams: stdout %v stderr %v stdin %v", tc.cmd.Stdout, tc.cmd.Stderr, tc.cmd.Stdin)
	}
	if slices.Contains(tc.cmd.Env, "GOPASS_DEBUG=true") {
		t.Fatal("GOPASS_DEBUG passed to gopass setup")
	}
	before, _ := c.counts()
	h.send(setupDoneMsg{name: "gopass setup"})
	if after, _ := c.counts(); after != before+1 {
		t.Fatal("no check after the setup")
	}
	if msg, _ := h.app.screens[1].Status(); msg != "gopass setup finished; checking again" {
		t.Fatalf("status %q", msg)
	}
}

func TestSetupCloneNeverShowsTheURL(t *testing.T) {
	const url = "https://user:hunter2@git.example.test/pass.git"
	h, _, _, ran := setupHarness(t)
	h.keys("s", "c")
	h.typeText("-bad")
	h.keys("enter")
	s := h.secretsScreen()
	if msg, isErr := s.Status(); !isErr || !strings.Contains(msg, "the clone URL cannot be used") || s.mode != secretsSetupURL || len(*ran) != 0 {
		t.Fatalf("status %q mode %v ran %d", msg, s.mode, len(*ran))
	}
	h.keys("ctrl+u")
	h.typeText(url)
	if v := h.view(); strings.Contains(v, "hunter2") || strings.Contains(v, "git.example.test") {
		t.Fatalf("URL drawn:\n%s", v)
	}
	h.keys("enter")
	if len(*ran) != 1 || !slices.Equal((*ran)[0].cmd.Args[1:], []string{"clone", url}) || (*ran)[0].name != "gopass clone" {
		t.Fatalf("ran %v", *ran)
	}
	if s.cloneURL != "" || s.urlInput.Value() != "" {
		t.Fatal("URL kept after gopass was started")
	}
	msg, _ := s.Status()
	if v := h.view(); strings.Contains(v+msg, "hunter2") {
		t.Fatalf("URL shown:\n%s\n%s", v, msg)
	}
	if strings.Contains(strings.Join((*ran)[0].intro, " "), "hunter2") || strings.Contains((*ran)[0].outcome(errors.New("x")), "hunter2") {
		t.Fatal("URL in the terminal messages")
	}
}

func TestSetupRefusals(t *testing.T) {
	// A store appeared meanwhile: nothing runs.
	h, c, _, ran := setupHarness(t)
	h.keys("s")
	c.set(func(f *fakeChecker) { f.probeErr = nil; f.info.Paths = []string{"x"} })
	h.keys("n")
	if msg, _ := h.app.screens[1].Status(); len(*ran) != 0 || msg != "gopass already has a store; manage it with gopass" {
		t.Fatalf("ran %d status %q", len(*ran), msg)
	}
	// Ready: s is refused at once.
	h.keys("s")
	if h.secretsScreen().mode != secretsNormal {
		t.Fatal("setup offered with a store")
	}
	// No terminal to hand over.
	h2, _, _, ran2 := setupHarness(t)
	h2.app.env.terminal = nil
	h2.keys("s")
	if msg, _ := h2.app.screens[1].Status(); len(*ran2) != 0 || !strings.Contains(msg, "envmgr secrets setup") {
		t.Fatalf("status %q", msg)
	}
	// esc while checking before the setup: nothing runs, esc again stays.
	block := make(chan struct{})
	defer close(block)
	h3, c3, _, ran3 := setupHarness(t)
	c3.set(func(f *fakeChecker) {
		f.probe = func(ctx context.Context) (secrets.StoreInfo, error) {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return secrets.StoreInfo{}, ctx.Err()
		}
	})
	h3.keys("s")
	h3.hold = true
	h3.keys("n")
	msgs := h3.runHeld()
	h3.keys("esc", "esc")
	h3.hold = false
	h3.send(recvMsg(t, msgs, "the setup check"))
	if h3.quit || len(*ran3) != 0 || h3.secretsScreen().mode != secretsNormal {
		t.Fatalf("quit %v ran %d", h3.quit, len(*ran3))
	}
}

func TestSecretsViewFitsAnySize(t *testing.T) {
	sizes := [][2]int{{120, 40}, {80, 24}, {60, 15}, {59, 14}, {40, 10}, {30, 8}, {24, 6}, {20, 5}, {10, 3}}
	modes := map[string][]string{
		"table": nil, "details": {"enter"}, "help": {"?"}, "end": {"G"},
	}
	for name, keys := range modes {
		for _, sz := range sizes {
			h := secretsTab(t, readyChecker("work/api"))
			h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			h.keys("tab")
			h.keys(keys...)
			checkFits(t, h.view(), sz[0], sz[1], name)
		}
	}
	for _, sz := range sizes {
		for _, keys := range [][]string{{"s"}, {"s", "c"}} {
			h, _, _, _ := setupHarness(t)
			h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			h.keys(keys...)
			checkFits(t, h.view(), sz[0], sz[1], keys)
		}
		h := secretsTab(t, missingChecker())
		h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		h.keys("tab")
		checkFits(t, h.view(), sz[0], sz[1], "not installed")
	}
	// Narrow: one state column.
	h := secretsTab(t, readyChecker("work/api"))
	h.app.Update(tea.WindowSizeMsg{Width: 50, Height: 20})
	h.keys("tab")
	if v := h.view(); !strings.Contains(v, "dev API_KEY  listed") || !strings.Contains(v, "dev DB_USER  MISSING") {
		t.Fatalf("narrow:\n%s", v)
	}
}

// No test ever finds a secret value in the Secrets tab: the fake reads
// nothing, but a provider used by activation in the same TUI does.
func TestSecretsTabNeverShowsValues(t *testing.T) {
	h := secretsTab(t, readyChecker("work/api", "work/db"))
	h.keys("tab", "T", "enter")
	assertNoSecretShown(t, h.view())
}
