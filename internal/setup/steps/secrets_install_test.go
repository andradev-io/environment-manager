package steps

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// scriptedInstaller is a GopassInstaller that returns what it was given.
type scriptedInstaller struct {
	op    setup.Operation
	err   error
	calls int
}

func (i *scriptedInstaller) Prepare(context.Context, *setup.Env, setup.Asker) (setup.Operation, error) {
	i.calls++
	return i.op, i.err
}

// The secrets step with Install set (phase 5 plan section 5, "The secrets
// step"): NotInstalled is "to do" and is delegated in attended runs only,
// with or without references; what the installer returns is the step's
// answer; under --yes nothing is delegated (skipped without references,
// needs a person with them); "open a new terminal" wins when gopass was
// installed in this run; UnknownVersion and TooOld get no install offer.
func TestSecretsDelegatesTheGopassInstall(t *testing.T) {
	someOp := &storeOp{}
	cases := []struct {
		name    string
		refs    bool
		err     error
		info    secrets.StoreInfo
		restart bool
		inst    *scriptedInstaller
		mode    runMode
		calls   int
		check   func(t *testing.T, op setup.Operation, err error)
	}{
		{name: "op, no refs", err: secrets.ErrNotInstalled, inst: &scriptedInstaller{op: someOp}, calls: 1,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != someOp || err != nil {
					t.Errorf("%v %v, want the installer's operation", op, err)
				}
			}},
		{name: "op, refs", refs: true, err: secrets.ErrNotInstalled, inst: &scriptedInstaller{op: someOp}, calls: 1,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != someOp || err != nil {
					t.Errorf("%v %v", op, err)
				}
			}},
		{name: "person needed", err: secrets.ErrNotInstalled, inst: &scriptedInstaller{err: &setup.PersonNeeded{Reason: "manual"}}, calls: 1,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != nil || !isPersonNeeded(err) {
					t.Errorf("%v %v", op, err)
				}
			}},
		{name: "installer has nothing, no refs", err: secrets.ErrNotInstalled, inst: &scriptedInstaller{}, calls: 1,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != nil || !errors.Is(err, setup.ErrSkip) {
					t.Errorf("%v %v", op, err)
				}
			}},
		{name: "yes, no refs", err: secrets.ErrNotInstalled, inst: &scriptedInstaller{op: someOp}, mode: yesRun,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != nil || !errors.Is(err, setup.ErrSkip) {
					t.Errorf("%v %v", op, err)
				}
			}},
		{name: "yes, refs", refs: true, err: secrets.ErrNotInstalled, inst: &scriptedInstaller{op: someOp}, mode: yesRun,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != nil || !isPersonNeeded(err) {
					t.Errorf("%v %v", op, err)
				}
			}},
		{name: "plan", err: secrets.ErrNotInstalled, inst: &scriptedInstaller{op: someOp}, mode: planRun,
			check: func(t *testing.T, op setup.Operation, err error) {
				if op != nil {
					t.Errorf("--plan got an operation")
				}
			}},
		{name: "just installed", refs: true, err: secrets.ErrNotInstalled, restart: true, inst: &scriptedInstaller{op: someOp}},
		{name: "too old", refs: true, err: secrets.ErrVersion, info: secrets.StoreInfo{Version: "1.10.0"}, inst: &scriptedInstaller{op: someOp}},
		{name: "unknown version", refs: true, err: secrets.ErrVersion, inst: &scriptedInstaller{op: someOp}},
		{name: "unknown version, no refs", err: secrets.ErrVersion, inst: &scriptedInstaller{op: someOp}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.refs {
				addRef(t, f, "dev", "DB", "work/db")
			}
			f.gopass.info, f.gopass.err = c.info, c.err
			f.d.o.GopassInstaller = c.inst
			env := f.newEnv(nil)
			env.Unattended = c.mode == yesRun
			env.PlanOnly = c.mode == planRun
			if c.restart {
				env.Restarts = []setup.Restart{{Kind: setup.RestartTerminal, Tools: []string{"gopass"}}}
			}
			st := f.detect(setup.IDSecrets, env)
			if st.State == setup.StateTodo || st.State == setup.StatePartial || st.State == setup.StateUnknown || st.State == setup.StateDone {
				op, err := prepare(t, f.step(setup.IDSecrets), env, st, failAsker{t})
				if c.check != nil {
					c.check(t, op, err)
				}
			} else if c.check != nil {
				t.Fatalf("state %s: the step would not be prepared", st.State)
			}
			if c.inst.calls != c.calls {
				t.Errorf("installer asked %d times, want %d (state %s)", c.inst.calls, c.calls, st.State)
			}
		})
	}
}

// engineGopassInstaller stands in for the follow-up adapter
// (packages_gopass.go): it prepares gopass with the install engine (built-in
// catalog, no package file) and returns the Packages step's operation type
// with the secrets.install question. It shows that adapter needs nothing
// else from this package.
type engineGopassInstaller struct{ w *pkgWorld }

func (g engineGopassInstaller) Prepare(ctx context.Context, env *setup.Env, ask setup.Asker) (setup.Operation, error) {
	svc := g.w.step.Service(env)
	req := packages.Request{Names: []string{"gopass"}, BuiltinOnly: true, IgnoreFile: true}
	prep, err := g.w.step.Host.Prepare(ctx, svc, req, install.Options{Unattended: env.Unattended, PlanOnly: env.PlanOnly})
	if err != nil {
		return nil, err
	}
	if len(prep.Steps()) == 0 {
		_ = prep.Close()
		return nil, preparedWithoutSteps(prep, false)
	}
	return newInstallOperation(prep, installOpConfig{
		Question: setup.Question{ID: "secrets.install", Text: "Install gopass now?"},
		Command:  func(string) []string { return []string{"envmgr", "secrets", "install"} },
	}), nil
}

// The secrets step runs the engine operation like the Packages step: the
// runner asks secrets.install (a person's yes; --yes never answers it), the
// installer runs held, and gopass not yet on PATH becomes "open a new
// terminal".
func TestSecretsInstallThroughTheEngineOperation(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.f.d.o.GopassInstaller = engineGopassInstaller{w}
	env := w.f.newEnv(nil)
	var stdout, stderr safeBuffer
	r, wp, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	wp.WriteString("y\n")
	wp.Close()
	opts := setup.Options{Steps: []setup.Step{w.f.step(setup.IDSecrets)}, Env: env, In: r, Terminal: true, Out: &stdout, Err: &stderr,
		Signals: make(chan os.Signal), Exit: func(int) {}}
	rep, err := setup.Run(context.Background(), opts)
	if code := exitcode.Code(err); code != 0 {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if got := strings.Join(w.pm.attaches, "\n"); got != "/opt/homebrew/bin/brew install --formula gopass" {
		t.Errorf("ran %q", got)
	}
	var e setup.Entry
	for _, x := range rep.Entries {
		if x.ID == setup.IDSecrets {
			e = x
		}
	}
	if e.Outcome != setup.Done || len(rep.Restarts) != 1 || rep.Restarts[0].Tools[0] != "gopass" {
		t.Errorf("outcome %s restarts %+v\n%s", e.Outcome, rep.Restarts, stderr.String())
	}
	// Under --yes the secrets step never delegates: nothing is installed.
	delete(w.pm.installed, "brew:gopass")
	yes := w.f.newEnv(nil)
	yes.Unattended = true
	opts = setup.Options{Steps: []setup.Step{w.f.step(setup.IDSecrets)}, Env: yes, Out: &stdout, Err: &stderr, Signals: make(chan os.Signal), Exit: func(int) {}}
	if _, err := setup.Run(context.Background(), opts); exitcode.Code(err) != 0 {
		t.Errorf("--yes: %v", err)
	}
	if len(w.pm.attaches) != 1 {
		t.Errorf("--yes installed gopass: %v", w.pm.attaches)
	}
}
