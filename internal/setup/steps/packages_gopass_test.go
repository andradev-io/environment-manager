package steps

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
)

const gopassBrew = "/opt/homebrew/bin/brew install --formula gopass"

// The adapter's operation: one action per engine step, the secrets.install
// question (never answerable by --yes), the install lock held from Prepare
// until Close, and nothing taken under --plan.
func TestGopassInstallerOperation(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	g := NewGopassInstaller(w.step)
	env := w.env(attendedRun)
	op, err := g.Prepare(context.Background(), env, failAsker{t})
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	acts := op.Preview()
	var runs []string
	for _, a := range acts {
		runs = append(runs, strings.Join(a.Runs, " "))
		if strings.Join(a.Command, " ") != "envmgr secrets install" || a.Elevated {
			t.Errorf("action %+v", a)
		}
	}
	// gnupg is not selected with brew (its gopass brings GnuPG).
	if strings.Join(runs, "\n") != gopassBrew+"\n/opt/homebrew/bin/brew install --formula git" {
		t.Errorf("preview %q", runs)
	}
	if q := op.Confirmation(); q.ID != "secrets.install" || q.Unattended {
		t.Errorf("question %+v", q)
	}
	// The lock is held: another install cannot start.
	if _, err := g.Prepare(context.Background(), env, failAsker{t}); !errors.Is(err, install.ErrLocked) {
		t.Errorf("second Prepare while the first holds the lock: %v", err)
	}
	if err := op.(setup.Closer).Close(); err != nil {
		t.Fatal(err)
	}
	op2, err := g.Prepare(context.Background(), env, failAsker{t})
	if err != nil || op2 == nil {
		t.Fatalf("Prepare after Close: %v %v", op2, err)
	}
	_ = op2.(setup.Closer).Close()

	// --plan takes no lock.
	plan := w.env(planRun)
	p1, err := g.Prepare(context.Background(), plan, failAsker{t})
	if err != nil || p1 == nil {
		t.Fatalf("plan Prepare: %v %v", p1, err)
	}
	held, err := g.Prepare(context.Background(), env, failAsker{t})
	if err != nil {
		t.Errorf("a --plan Prepare held the lock: %v", err)
	}
	_ = held.(setup.Closer).Close()
	_ = p1.(setup.Closer).Close()
	if _, a := w.pm.counts(); a != 0 {
		t.Errorf("Prepare ran an installer: %v", w.pm.attaches)
	}
}

// The Packages step declined, then the gopass install in the same run: the
// Packages operation's lock is released by the runner, so gopass installs.
func TestGopassInstallAfterDeclinedPackages(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	w.pm.installed["brew:git"] = true
	w.f.d.o.GopassInstaller = NewGopassInstaller(w.step)
	env := w.env(attendedRun)
	r, wp, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// Packages: group 1, then no. Secrets: yes.
	wp.WriteString("1\nn\ny\n")
	wp.Close()
	var stdout, stderr safeBuffer
	opts := setup.Options{Steps: []setup.Step{w.step, w.f.step(setup.IDSecrets)}, Env: env, In: r, Terminal: true, Out: &stdout, Err: &stderr,
		Signals: make(chan os.Signal), Exit: func(int) {}}
	rep, err := setup.Run(context.Background(), opts)
	if code := exitcode.Code(err); code != 0 {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if got := strings.Join(w.pm.attaches, "\n"); got != gopassBrew {
		t.Errorf("ran %q\n%s", got, stderr.String())
	}
	if strings.Contains(stderr.String(), "another envmgr package install is running") {
		t.Errorf("the gopass install met the Packages step's lock:\n%s", stderr.String())
	}
	for _, e := range rep.Entries {
		switch e.ID {
		case setup.IDPackages:
			if e.Outcome != setup.Skipped {
				t.Errorf("packages %s", e.Outcome)
			}
		case setup.IDSecrets:
			if e.Outcome != setup.Done {
				t.Errorf("secrets %s", e.Outcome)
			}
		}
	}
	if !strings.Contains(stderr.String(), "secrets.install") && !strings.Contains(stderr.String(), "Install gopass") {
		t.Errorf("no gopass question:\n%s", stderr.String())
	}
}

// Nothing envmgr may run (Debian without nix or brew): a person is needed,
// with the gopass setup text and this command's retry, not the engine's
// "<command> <name>"; the lock is not kept.
func TestGopassInstallerNothingToRun(t *testing.T) {
	debian := platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "debian", VersionID: "13"}}
	w := newPkgWorld(t, debian)
	g := NewGopassInstaller(w.step)
	env := w.env(attendedRun)
	op, err := g.Prepare(context.Background(), env, failAsker{t})
	var pn *setup.PersonNeeded
	if op != nil || !errors.As(err, &pn) {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	var text []string
	for _, l := range pn.Leftovers {
		text = append(text, l.Text+" | "+l.Command)
		if strings.Contains(l.Command, "secrets install gopass") || strings.Contains(l.Command, "secrets install git") {
			t.Errorf("engine retry leaked: %q", l.Command)
		}
	}
	all := strings.Join(text, "\n")
	for _, want := range []string{"packages.gopass.pw", "gopass-archive-keyring", "https://www.gopass.pw/docs/setup"} {
		if !strings.Contains(all, want) {
			t.Errorf("leftovers lack %q:\n%s", want, all)
		}
	}
	if q, a := w.pm.counts(); q+a != 0 {
		t.Errorf("ran %v %v", w.pm.queries, w.pm.attaches)
	}
	// The lock was released: a Packages-style Prepare can take it.
	if _, err := g.Prepare(context.Background(), env, failAsker{t}); errors.Is(err, install.ErrLocked) {
		t.Error("the lock was kept")
	}
}

// brew says gopass is installed, but the gopass check finds none on this PATH
// (a new PATH not seen yet, or the folder missing from PATH): not "already
// done", but a person is needed, saying so.
func TestGopassInstallerPresentButNotOnPath(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.pm.installed["brew:gopass"] = true
	w.pm.installed["brew:git"] = true
	g := NewGopassInstaller(w.step)
	env := w.env(attendedRun)
	op, err := g.Prepare(context.Background(), env, failAsker{t})
	var pn *setup.PersonNeeded
	if op != nil || !errors.As(err, &pn) || errors.Is(err, setup.ErrAlreadyDone) {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	if !strings.Contains(pn.Reason, "gopass is installed by brew, but not found on this PATH") {
		t.Errorf("reason %q", pn.Reason)
	}
	if len(pn.Leftovers) == 0 || !strings.Contains(pn.Leftovers[0].Text, "open a new terminal") || pn.Leftovers[0].Command != "envmgr secrets status" {
		t.Errorf("leftovers %+v", pn.Leftovers)
	}
	if _, a := w.pm.counts(); a != 0 {
		t.Errorf("ran %v", w.pm.attaches)
	}

	// Through the whole wizard: the Secrets step needs a person, exit 3.
	w.f.d.o.GopassInstaller = NewGopassInstaller(w.step)
	r, wp, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	wp.Close()
	var stdout, stderr safeBuffer
	opts := setup.Options{Steps: []setup.Step{w.f.step(setup.IDSecrets)}, Env: w.env(attendedRun), In: r, Terminal: true, Out: &stdout, Err: &stderr,
		Signals: make(chan os.Signal), Exit: func(int) {}}
	rep, err := setup.Run(context.Background(), opts)
	if code := exitcode.Code(err); code != 3 {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	for _, e := range rep.Entries {
		if e.ID == setup.IDSecrets && e.Outcome != setup.NeedsPerson {
			t.Errorf("secrets %s\n%s", e.Outcome, stderr.String())
		}
	}
	if !strings.Contains(stderr.String(), "not found on this PATH") {
		t.Errorf("not said:\n%s", stderr.String())
	}
}

// runSecrets runs the wizard with the Secrets step only, with input typed.
func runSecrets(t *testing.T, w *pkgWorld, input string) (*setup.Report, int, string) {
	t.Helper()
	w.f.d.o.GopassInstaller = NewGopassInstaller(w.step)
	r, wp, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	wp.WriteString(input)
	wp.Close()
	var stdout, stderr safeBuffer
	opts := setup.Options{Steps: []setup.Step{w.f.step(setup.IDSecrets)}, Env: w.env(attendedRun), In: r, Terminal: true, Out: &stdout, Err: &stderr,
		Signals: make(chan os.Signal), Exit: func(int) {}}
	rep, err := setup.Run(context.Background(), opts)
	return rep, exitcode.Code(err), stderr.String()
}

func secretsEntry(t *testing.T, rep *setup.Report) setup.Entry {
	t.Helper()
	for _, e := range rep.Entries {
		if e.ID == setup.IDSecrets {
			return e
		}
	}
	t.Fatal("no secrets entry")
	return setup.Entry{}
}

const gitBrew = "/opt/homebrew/bin/brew install --formula git"

// brew reports gopass installed but it is not on this PATH, and git is
// missing: the off-PATH text comes before the question, the question does
// not promise gopass, and after installing git the step needs a person
// (exit 3) with the off-PATH leftover first.
func TestGopassOffPathWithOtherSteps(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.pm.installed["brew:gopass"] = true
	rep, code, stderr := runSecrets(t, w, "y\n")
	if code != 3 {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	if got := strings.Join(w.pm.attaches, "\n"); got != gitBrew {
		t.Errorf("ran %q", got)
	}
	e := secretsEntry(t, rep)
	if e.Outcome != setup.NeedsPerson || len(e.Leftovers) == 0 || !strings.Contains(e.Leftovers[0].Text, "not found on this PATH") || e.Leftovers[0].Command != "envmgr secrets status" {
		t.Errorf("entry %+v\n%s", e, stderr)
	}
	off := strings.Index(stderr, "not found on this PATH")
	q := strings.Index(stderr, "Install git with these commands now? (None of them installs gopass.)")
	if off < 0 || q < 0 || off > q {
		t.Errorf("off-PATH text at %d, question at %d:\n%s", off, q, stderr)
	}
	if strings.Contains(stderr, "Install gopass with these commands now?") {
		t.Errorf("the question promises gopass:\n%s", stderr)
	}
}

// The same, answered no: nothing runs, the text was shown, exit 0 (skipped).
func TestGopassOffPathRefused(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.pm.installed["brew:gopass"] = true
	rep, code, stderr := runSecrets(t, w, "n\n")
	if code != 0 || len(w.pm.attaches) != 0 {
		t.Fatalf("exit %d ran %v\n%s", code, w.pm.attaches, stderr)
	}
	if e := secretsEntry(t, rep); e.Outcome != setup.Skipped {
		t.Errorf("outcome %s", e.Outcome)
	}
	if !strings.Contains(stderr, "not found on this PATH") {
		t.Errorf("not said:\n%s", stderr)
	}
}

// A failed git install wins over the off-PATH "needs a person": exit 1,
// and the off-PATH leftover is still listed.
func TestGopassOffPathFailedInstallWins(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.pm.installed["brew:gopass"] = true
	w.pm.exit["brew:git"] = 1
	rep, code, stderr := runSecrets(t, w, "y\n")
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	e := secretsEntry(t, rep)
	if e.Outcome != setup.Failed {
		t.Errorf("outcome %s", e.Outcome)
	}
	found := false
	for _, l := range e.Leftovers {
		found = found || strings.Contains(l.Text, "not found on this PATH")
	}
	if !found {
		t.Errorf("leftovers %+v", e.Leftovers)
	}
}

// gopass among the steps: the question and the result are as before
// (Install gopass..., done, no off-PATH text).
func TestGopassAmongStepsUnchanged(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.pm.installed["brew:git"] = true
	rep, code, stderr := runSecrets(t, w, "y\n")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "Install gopass with these commands now?") || strings.Contains(stderr, "not found on this PATH") {
		t.Errorf("stderr:\n%s", stderr)
	}
	if e := secretsEntry(t, rep); e.Outcome != setup.Done {
		t.Errorf("outcome %s", e.Outcome)
	}
	if got := strings.Join(w.pm.attaches, "\n"); got != gopassBrew {
		t.Errorf("ran %q", got)
	}
	// Both missing: one question naming gopass, both installed, done.
	w2 := newPkgWorld(t, macMachine, brewManager)
	rep2, code2, stderr2 := runSecrets(t, w2, "y\n")
	if code2 != 0 || secretsEntry(t, rep2).Outcome != setup.Done || !strings.Contains(stderr2, "Install gopass with these commands now?") {
		t.Errorf("both: exit %d\n%s", code2, stderr2)
	}
}

// --yes: the operation is still only a person's (the secrets step does not
// delegate under --yes at all; if it ever did, the question would not be
// answerable).
func TestGopassInstallerUnattendedQuestion(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	g := NewGopassInstaller(w.step)
	op, err := g.Prepare(context.Background(), w.env(yesRun), failAsker{t})
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	defer op.(setup.Closer).Close()
	if op.Confirmation().Unattended {
		t.Error("secrets.install is answerable by --yes")
	}
}
