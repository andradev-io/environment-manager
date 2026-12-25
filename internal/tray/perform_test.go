package tray

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// trayHomeVars are the home and config folders every test of this package
// runs with pointed at temp folders (section 12), ENVMGR_HOME first.
var trayHomeVars = []string{"ENVMGR_HOME", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"}

// realEnviron is the environment this test binary started with, before
// TestMain moved the homes. Only the go build of the fake gopass gets it, so
// the toolchain finds its own build cache and modules as the `go test` that
// runs this binary does; no test reads or writes those folders itself.
var realEnviron []string

// tempHomes is the temp folder that holds the homes TestMain set.
var tempHomes string

// TestMain points every home and config folder at a folder of its own under
// a new temp folder for the whole package, so no tray test can reach the
// real ones (a test may still move one to its own t.TempDir).
func TestMain(m *testing.M) {
	realEnviron = os.Environ()
	dir, err := os.MkdirTemp("", "envmgr-tray-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, k := range trayHomeVars {
		d := filepath.Join(dir, k)
		if err := os.Mkdir(d, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Setenv(k, d)
	}
	tempHomes = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// Every test of the package runs with the homes TestMain set: each one is a
// folder under tempHomes, never the value this binary started with.
func TestEveryTrayTestRunsWithTempHomes(t *testing.T) {
	start := map[string]string{}
	for _, kv := range realEnviron {
		if k, v, ok := strings.Cut(kv, "="); ok {
			start[strings.ToUpper(k)] = v
		}
	}
	for _, k := range trayHomeVars {
		v := os.Getenv(k)
		if tempHomes == "" || filepath.Dir(v) != tempHomes || v == start[k] {
			t.Errorf("%s is not a temp folder of this test binary", k)
		}
	}
}

// testHome is a temp envmgr home (ENVMGR_HOME points at it too) with a profile
// "prod" holding a literal and a gopass reference, and a plain profile "dev".
// The other homes move to temp folders of the test too.
func testHome(t *testing.T) (*profile.Store, *selected.Selector) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	for _, k := range trayHomeVars[1:] {
		t.Setenv(k, t.TempDir())
	}
	st := &profile.Store{Dir: dir}
	if err := st.SetVar("prod", "URL", "https://prod"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("prod", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/prod"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetVar("dev", "URL", "https://dev"); err != nil {
		t.Fatal(err)
	}
	return st, selected.For(st)
}

// state reads what the tray's poll reads from the store and the selection
// (the Windows-only autostart and theme flags are left out).
func state(t *testing.T, st *profile.Store, sel *selected.Selector) State {
	t.Helper()
	names, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	s, err := sel.Get()
	if err != nil {
		t.Fatal(err)
	}
	return State{Profiles: names, Selected: s.Profile, SelectedEnv: s.Env, SelectedHosts: s.Hosts}
}

// fakeGopass builds testdata/fakegopass as "gopass" into a new directory put
// first on PATH, checks that it records calls, and returns its call log path.
func fakeGopass(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH; cannot build the fake gopass")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "gopass")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", exe, "./testdata/fakegopass")
	// The toolchain's own environment (realEnviron), for this machine even
	// under a cross GOOS.
	cmd.Env = append(append([]string(nil), realEnviron...), "GOOS=", "GOARCH=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the fake gopass: %v\n%s", err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	found, err := exec.LookPath("gopass")
	if err != nil || filepath.Dir(found) != dir {
		t.Fatalf("gopass on PATH is %q (%v), not the fake in %s", found, err, dir)
	}
	logPath := filepath.Join(dir, "calls.log")
	_ = exec.Command(found, "--version").Run() // exits 1 on purpose
	if b, err := os.ReadFile(logPath); err != nil || strings.TrimSpace(string(b)) != "--version" {
		t.Fatalf("the fake does not record calls: %q %v", b, err)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	return logPath
}

type recorder struct{ calls []string }

func (r *recorder) effects(sel *selected.Selector) Effects {
	return Effects{
		Selector:   sel,
		ApplyHosts: func(p string) error { r.calls = append(r.calls, "apply "+p); return nil },
		OpenTUI:    func() error { r.calls = append(r.calls, "tui"); return nil },
		OpenFolder: func() error { r.calls = append(r.calls, "folder"); return nil },
		SetAutostart: func(on bool) error {
			r.calls = append(r.calls, map[bool]string{true: "autostart on", false: "autostart off"}[on])
			return nil
		},
		Quit: func() { r.calls = append(r.calls, "quit") },
	}
}

// Done-when 6 of the phase 2 plan: every menu action, performed on a profile
// with a secret reference, never starts gopass (the tray reads no secret;
// shells resolve the profile in their own hook). This covers Perform; that the
// Windows app.click does nothing else is checked by review and by hand.
func TestEveryMenuActionOnASecretProfileStartsNoGopass(t *testing.T) {
	st, sel := testHome(t)
	calls := fakeGopass(t)
	rec := &recorder{}
	fx := rec.effects(sel)

	slotOf := func(m Model, name string) int {
		for i, s := range m.Slots {
			if s.Visible && s.Profile == name {
				return i
			}
		}
		t.Fatalf("profile %q not in the menu", name)
		return -1
	}
	seen := map[TargetKind]bool{}
	click := func(kind TargetKind, wantAct ActionKind) {
		t.Helper()
		m := Build(state(t, st, sel))
		tg := Target{Kind: kind}
		if kind == TargetEnv || kind == TargetHosts || kind == TargetApplyHosts {
			tg.Slot = slotOf(m, "prod")
		}
		act := React(m, tg)
		if act.Kind != wantAct {
			t.Fatalf("React(%+v) = %+v, want kind %d", tg, act, wantAct)
		}
		if err := Perform(act, fx); err != nil {
			t.Fatalf("Perform(%+v): %v", act, err)
		}
		seen[kind] = true
	}
	click(TargetEnv, ActSelect)   // prod: env
	click(TargetHosts, ActSelect) // prod: env + hosts
	click(TargetRetry, ActRetry)  // rewrite prod env + hosts
	click(TargetApplyHosts, ActApplyHosts)
	click(TargetEnv, ActSelect)  // prod: hosts only
	click(TargetHosts, ActClear) // last scope off
	click(TargetEnv, ActSelect)  // prod: env again
	click(TargetNone, ActClear)
	click(TargetOpenTUI, ActOpenTUI)
	click(TargetOpenFolder, ActOpenFolder)
	click(TargetAutostart, ActSetAutostart)
	click(TargetQuit, ActQuit)

	for k := TargetEnv; k <= TargetQuit; k++ {
		if !seen[k] {
			t.Errorf("menu target %d was never performed", k)
		}
	}
	if want := []string{"apply prod", "tui", "folder", "autostart on", "quit"}; !reflect.DeepEqual(rec.calls, want) {
		t.Errorf("effects = %q, want %q", rec.calls, want)
	}
	if s, _ := sel.Get(); s.Profile != "" {
		t.Errorf("final selection = %+v, want cleared", s)
	}
	if b, err := os.ReadFile(calls); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the tray started gopass: %q (%v)", b, err)
	}
}

func TestRetryRewritesTheSelectionWithTheSameScopes(t *testing.T) {
	st, sel := testHome(t)
	if err := sel.SetScoped("prod", selected.Scopes{Env: true, Hosts: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := sel.Get()
	m := Build(state(t, st, sel))
	if m.Retry != (Retry{Enabled: true, Profile: "prod", Env: true, Hosts: true}) {
		t.Fatalf("retry item = %+v", m.Retry)
	}
	act := React(m, Target{Kind: TargetRetry})
	if act != (Action{Kind: ActRetry, Profile: "prod", Env: true, Hosts: true}) {
		t.Fatalf("React = %+v", act)
	}
	time.Sleep(20 * time.Millisecond) // a visibly later updatedAt on coarse clocks
	if err := Perform(act, Effects{Selector: sel}); err != nil {
		t.Fatal(err)
	}
	after, _ := sel.Get()
	if after.Profile != "prod" || !after.Env || !after.Hosts || !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("before %+v after %+v", before, after)
	}
	// Hosts only keeps hosts only.
	if err := sel.SetScoped("prod", selected.Scopes{Hosts: true}); err != nil {
		t.Fatal(err)
	}
	act = React(Build(state(t, st, sel)), Target{Kind: TargetRetry})
	if err := Perform(act, Effects{Selector: sel}); err != nil {
		t.Fatal(err)
	}
	if s, _ := sel.Get(); s.Profile != "prod" || s.Env || !s.Hosts {
		t.Fatalf("hosts only retried as %+v", s)
	}
}

func TestRetryIsDisabledWithoutAUsableSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		st   State
	}{
		{"nothing selected", State{Profiles: []string{"a"}}},
		{"deleted profile", State{Profiles: []string{"a"}, Selected: "gone", SelectedEnv: true}},
		{"no scope", State{Profiles: []string{"a"}, Selected: "a"}},
	} {
		m := Build(tc.st)
		if m.Retry.Enabled {
			t.Errorf("%s: retry enabled: %+v", tc.name, m.Retry)
		}
		if got := React(m, Target{Kind: TargetRetry}); got != (Action{}) {
			t.Errorf("%s: React = %+v", tc.name, got)
		}
	}
	// Enabling and disabling the item is one menu change.
	off := Build(State{Profiles: []string{"a"}})
	on := Build(State{Profiles: []string{"a"}, Selected: "a", SelectedEnv: true})
	d := Diff(off, on)
	found := false
	for _, c := range d {
		found = found || c.What == "retry"
	}
	if !found {
		t.Fatalf("diff %v has no retry change", d)
	}
}

func TestRetryLeavesAChangedOrDeletedSelectionAlone(t *testing.T) {
	st, sel := testHome(t)
	if err := sel.SetScoped("prod", selected.Scopes{Env: true}); err != nil {
		t.Fatal(err)
	}
	act := React(Build(state(t, st, sel)), Target{Kind: TargetRetry})

	// Changed from the CLI after the menu was drawn: the newer choice stays.
	if err := sel.SetScoped("dev", selected.Scopes{Env: true}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(sel.Path())
	if err := Perform(act, Effects{Selector: sel}); !errors.Is(err, ErrSelectionChanged) {
		t.Fatalf("changed selection: err = %v", err)
	}
	if now, _ := os.ReadFile(sel.Path()); string(now) != string(raw) {
		t.Fatalf("selection rewritten: %s", now)
	}

	// Profile deleted after the menu was drawn: refused, file unchanged.
	if err := sel.SetScoped("prod", selected.Scopes{Env: true}); err != nil {
		t.Fatal(err)
	}
	act = React(Build(state(t, st, sel)), Target{Kind: TargetRetry})
	if err := st.Delete("prod"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(sel.Path())
	if err := Perform(act, Effects{Selector: sel}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("deleted profile: err = %v", err)
	}
	if now, _ := os.ReadFile(sel.Path()); string(now) != string(raw) {
		t.Fatalf("selection rewritten: %s", now)
	}
}

func TestPerformWithoutEffects(t *testing.T) {
	for _, act := range []Action{
		{Kind: ActSelect, Profile: "a", Env: true}, {Kind: ActClear}, {Kind: ActRetry, Profile: "a", Env: true},
		{Kind: ActApplyHosts, Profile: "a"}, {Kind: ActOpenTUI}, {Kind: ActOpenFolder}, {Kind: ActSetAutostart}, {Kind: ActionKind(99)},
	} {
		if err := Perform(act, Effects{}); err == nil {
			t.Errorf("Perform(%+v) with no effects succeeded", act)
		}
	}
	if err := Perform(Action{}, Effects{}); err != nil {
		t.Errorf("nothing: %v", err)
	}
	if err := Perform(Action{Kind: ActQuit}, Effects{}); err != nil {
		t.Errorf("quit with no func: %v", err)
	}
}

// The approval console stays open on every way `pending approve` ends
// because of --pause, not -NoExit (fix round FX-C): `pending approve --pause`
// waits for Enter after any outcome or error, a mistyped command line
// included (the installcmd tests pin that), and then the window closes with
// envmgr, as its "Press Enter to close this window" says. So the PowerShell
// console's argv is exactly -NoLogo -Command "& '<exe>' packages pending
// approve <id> --pause", with no -NoExit (which would leave a PowerShell
// prompt behind after the pause), and the Windows Terminal tab's ends with
// the same --pause.
func TestPendingConsoleArgvRunsApproveWithPause(t *testing.T) {
	exe, id := `C:\Program Files\envmgr's\envmgr.exe`, strings.Repeat("c", 32)
	type call struct {
		how, path string
		args      []string
	}
	var calls []call
	l := Launcher{
		Getenv: func(k string) string { return map[string]string{"ENVMGR_HOME": `C:\h`}[k] },
		LookPath: func(f string) (string, error) {
			return map[string]string{"wt.exe": `C:\wt\wt.exe`, "powershell.exe": `C:\ps\powershell.exe`}[f], nil
		},
		Start:   func(p string, a []string) error { calls = append(calls, call{"start", p, a}); return nil },
		Console: func(p string, a []string) error { calls = append(calls, call{"console", p, a}); return nil },
	}
	if err := OpenPendingApproval(l, exe, id); err != nil {
		t.Fatal(err)
	}
	wantPS := []string{"-NoLogo", "-Command", `& 'C:\Program Files\envmgr''s\envmgr.exe' packages pending approve ` + id + " --pause"}
	if len(calls) != 1 || calls[0].how != "console" || calls[0].path != `C:\ps\powershell.exe` || !reflect.DeepEqual(calls[0].args, wantPS) {
		t.Fatalf("PowerShell console: %+v, want %q", calls, wantPS)
	}
	for _, a := range calls[0].args {
		if strings.EqualFold(a, "-NoExit") {
			t.Fatal("the approval console has -NoExit")
		}
	}

	// ENVMGR_HOME unset: the Windows Terminal tab, ending with --pause too.
	calls = nil
	l.Getenv = func(string) string { return "" }
	if err := OpenPendingApproval(l, exe, id); err != nil {
		t.Fatal(err)
	}
	wantWT := []string{"new-tab", "--title", "envmgr", exe, "packages", "pending", "approve", id, "--pause"}
	if len(calls) != 1 || calls[0].how != "start" || calls[0].path != `C:\wt\wt.exe` || !reflect.DeepEqual(calls[0].args, wantWT) {
		t.Fatalf("Windows Terminal tab: %+v, want %q", calls, wantWT)
	}
}
