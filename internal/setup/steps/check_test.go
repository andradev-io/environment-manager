package steps

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

func finding(t *testing.T, st setup.Status, item string) setup.Finding {
	t.Helper()
	for _, f := range st.Findings {
		if f.Item == item {
			return f
		}
	}
	t.Fatalf("no finding %q in %s", item, findingText(st))
	return setup.Finding{}
}

func TestCheckReportsAndIsDone(t *testing.T) {
	f := newFixture(t)
	needGit(t)
	env := f.newEnv(nil)
	st := f.detect(setup.IDCheck, env)
	wantState(t, st, setup.StateDone)
	if g := finding(t, st, "git"); !strings.Contains(g.Detail, "git version 2.99.0") {
		t.Errorf("git: %+v", g)
	}
	if e := finding(t, st, "envmgr"); e.Fix == "" {
		t.Errorf("envmgr not on PATH has no fix: %+v", e)
	}
	if h := finding(t, st, "ENVMGR_HOME"); h.State != setup.StateDone || !strings.Contains(h.Detail, f.em) {
		t.Errorf("home: %+v", h)
	}
	// The check never needs a person: Prepare has nothing.
	if op, err := f.step(setup.IDCheck).Prepare(context.Background(), env, st, &scripted{t: t}); op != nil || err != nil {
		t.Errorf("%v %v", op, err)
	}
}

func TestCheckWithoutGit(t *testing.T) {
	f := newFixture(t)
	f.d.sys.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	st := f.detect(setup.IDCheck, f.newEnv(nil))
	wantState(t, st, setup.StateDone)
	g := finding(t, st, "git")
	if g.State != setup.StateBlocked || !strings.Contains(g.Fix, "git-scm.com") {
		t.Errorf("%+v", g)
	}
	// The summary lists it by hand, without changing the exit code.
	r := f.run(yesRun, nil, "")
	if r.code != 0 || !strings.Contains(r.stderr, "git-scm.com") {
		t.Errorf("exit %d\n%s", r.code, r.stderr)
	}
}

// Elevated Windows with programs not allowed: git is not run.
func TestCheckElevatedRunsNoProgram(t *testing.T) {
	f := newFixture(t)
	needGit(t)
	env := f.newEnv(nil)
	env.Machine = platform.Machine{OS: "windows", Privilege: platform.Privilege{Elevated: true},
		Shells: []platform.Shell{{Kind: shell.PowerShell, Variant: "windows-powershell"}}}
	env.ProgramsNotAllowed = true
	st := f.detect(setup.IDCheck, env)
	if g := finding(t, st, "git"); g.State != setup.StateUnknown || !strings.Contains(g.Detail, "administrator") {
		t.Errorf("%+v", g)
	}
	if f.queryCount() != 0 {
		t.Errorf("ran %v", f.queries)
	}
}

// The policy is read with the system's own powershell.exe, without the
// variables that change it, and a blocking policy is advice, not a change.
func TestCheckExecutionPolicy(t *testing.T) {
	f := newFixture(t)
	var got []string
	var gotEnv []string
	f.d.sys.systemDir = func() string { return `C:\Windows\System32` }
	f.d.sys.output = func(ctx context.Context, argv []string, environ []string) (string, error) {
		got, gotEnv = argv, environ
		return "Restricted\r\n", nil
	}
	env := f.newEnv(nil)
	env.Environ = append(env.Environ, "PSExecutionPolicyPreference=Bypass", "PSModulePath=x")
	env.Machine = platform.Machine{OS: "windows", Shells: []platform.Shell{{Kind: shell.PowerShell, Variant: "windows-powershell"}}}
	st := f.detect(setup.IDCheck, env)
	p := finding(t, st, "policy")
	if p.State != setup.StateTodo || !strings.Contains(p.Fix, "Set-ExecutionPolicy") {
		t.Errorf("%+v", p)
	}
	if len(got) == 0 || !strings.HasSuffix(strings.ToLower(got[0]), `powershell.exe`) || !strings.HasPrefix(got[0], `C:\Windows\System32`) {
		t.Errorf("argv %v", got)
	}
	// PSModulePath is replaced by the system's module folder (TestPowerShellProbeEnvironment).
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "PSExecutionPolicyPreference=") || kv == "PSModulePath=x" {
			t.Errorf("passed %s", kv)
		}
	}
}

func TestTemporaryBinary(t *testing.T) {
	tmp := t.TempDir()
	if _, ok := temporaryBinary(tmp+"/go-build123/b001/exe/envmgr", nil, tmp); !ok {
		t.Error("go run binary not recognised")
	}
	if _, ok := temporaryBinary(fakeExe(), []string{"GOCACHE=" + tmp}, tmp); ok {
		t.Error("installed binary taken as temporary")
	}
}
