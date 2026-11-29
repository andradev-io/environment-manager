package steps

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/setup"
)

func profileRef(path, field string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}
}

// noStore makes the interface fake report an installed gopass without a store.
func (f *fixture) noStore() {
	f.gopass.info, f.gopass.err = secrets.StoreInfo{Executable: "/usr/bin/gopass", Version: "1.17.4"}, secrets.ErrNoStore
}

// pipeWith is a read end holding input (write end closed).
func pipeWith(t *testing.T, input string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	if _, err := w.WriteString(input); err != nil {
		t.Fatal(err)
	}
	w.Close()
	return r
}

// A new store: the menu, a preview naming the command and what runs, then
// gopass on this terminal (stdin attached, its stdout on the stderr side,
// the cleaned environment, IO.Hold held), then the store checked again.
func TestSecretsStoreSetupNew(t *testing.T) {
	f := newFixture(t)
	f.noStore()
	script := f.useFakeBin(true, resolvetest.Rule{Args: []string{"setup"}, Stdout: "fake gopass: store created\n"})
	// An active envmgr profile in the environment: gopass must not see it.
	f.env.Environ = append(f.env.Environ, "ENVMGR_PROFILE=parentchosen")
	env := f.newEnv(nil)
	st := f.detect(setup.IDSecrets, env)
	wantState(t, st, setup.StateTodo)

	rig := f.termAsker("1\n")
	before := snapshot(t, f.home, f.em)
	op, err := prepare(t, f.step(setup.IDSecrets), env, st, rig.ask)
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v\n%s", op, err, rig.out.String())
	}
	if snapshot(t, f.home, f.em) != before {
		t.Error("Prepare wrote something")
	}
	acts := op.Preview()
	if len(acts) != 1 || !slices.Equal(acts[0].Command, []string{"envmgr", "secrets", "setup"}) || !slices.Equal(acts[0].Runs[1:], []string{"setup"}) {
		t.Fatalf("preview %+v", acts)
	}
	if len(script.Calls()) != 0 {
		t.Fatal("gopass ran before Run")
	}

	in := pipeWith(t, "typed for gopass\n")
	f.d.runSetup = func(cmd *exec.Cmd) error {
		if cmd.Stdin != in {
			t.Error("gopass does not get envmgr's stdin")
		}
		if cmd.Stdout == nil || cmd.Stdout != cmd.Stderr {
			t.Error("gopass's stdout is not set to the stderr terminal explicitly")
		}
		if !slices.Equal(cmd.Args[1:], acts[0].Runs[1:]) {
			t.Errorf("runs %v, previewed %v", cmd.Args, acts[0].Runs)
		}
		err := cmd.Run()
		f.gopass.info, f.gopass.err = ready(), nil // the store now exists
		return err
	}
	res, out, h := runAttended(t, context.Background(), op, in)
	if res.Outcome != setup.Done || res.Err != nil {
		t.Fatalf("Run: %v %v\n%s", res.Outcome, res.Err, out)
	}
	if !strings.Contains(out, "fake gopass: store created") {
		t.Errorf("gopass's output did not reach the terminal:\n%s", out)
	}
	if h.taken != 1 || h.released != 1 {
		t.Errorf("hold taken %d, released %d", h.taken, h.released)
	}
	calls := script.Calls()
	if len(calls) != 1 || !slices.Equal(calls[0].Args, []string{"setup"}) {
		t.Fatalf("gopass calls %+v", calls)
	}
	if v, ok := calls[0].Lookup("ENVMGR_PROFILE"); ok {
		t.Errorf("gopass saw the active profile (%s): the environment was not cleaned", v)
	}
	if got := fakeStdins(t); len(got) != 1 || got[0] != "typed for gopass\n" {
		t.Errorf("gopass read %q on stdin", got)
	}
	// Idempotence: no reference, a ready store: nothing to do any more.
	wantState(t, f.detect(setup.IDSecrets, env), setup.StateNotApplicable)
}

// The first Ctrl-C cancels the run's context, but the gopass the person is
// typing into is not killed (context.WithoutCancel); the check afterwards
// sees the cancel and reports an interruption.
func TestSecretsStoreSetupNotKilledByCancel(t *testing.T) {
	f := newFixture(t)
	f.noStore()
	script := f.useFakeBin(true, resolvetest.Rule{Args: []string{"setup"}})
	env := f.newEnv(nil)
	op, err := prepare(t, f.step(setup.IDSecrets), env, f.detect(setup.IDSecrets, env), f.termAsker("1\n").ask)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.d.runSetup = func(cmd *exec.Cmd) error {
		cancel() // Ctrl-C while gopass runs
		return cmd.Run()
	}
	res, out, _ := runAttended(t, ctx, op, pipeWith(t, ""))
	if res.Outcome != setup.Interrupted {
		t.Errorf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if n := len(script.Calls()); n != 1 {
		t.Errorf("gopass ran %d times: it was killed or never started", n)
	}
}

// A clone: the address is typed once, checked with gopass's own rules (the
// refusal does not repeat it), given to gopass, and never shown, printed or
// kept anywhere else.
func TestSecretsStoreCloneNeverShowsTheAddress(t *testing.T) {
	const token = "tok3n-SECRET-42"
	url := "https://user:" + token + "@example.invalid/store.git"
	f := newFixture(t)
	f.noStore()
	script := f.useFakeBin(true, resolvetest.Rule{Args: []string{"clone", url}, Stdout: "fake gopass: cloned\n"})
	env := f.newEnv(nil)
	rig := f.termAsker("2\n-x" + token + "\n" + url + "\n")
	op, err := prepare(t, f.step(setup.IDSecrets), env, f.detect(setup.IDSecrets, env), rig.ask)
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v\n%s", op, err, rig.out.String())
	}
	if !strings.Contains(rig.out.String(), "starts with") {
		t.Errorf("the bad address was not refused:\n%s", rig.out.String())
	}
	acts := op.Preview()
	if !slices.Equal(acts[0].Command, []string{"envmgr", "secrets", "setup", "--clone", "<url>"}) || !slices.Equal(acts[0].Runs[1:], []string{"clone", "<url>"}) || !acts[0].Network {
		t.Errorf("preview %+v", acts[0])
	}
	f.d.runSetup = func(cmd *exec.Cmd) error {
		err := cmd.Run()
		f.gopass.info, f.gopass.err = ready(), nil
		return err
	}
	res, out, _ := runAttended(t, context.Background(), op, pipeWith(t, ""))
	if res.Outcome != setup.Done {
		t.Fatalf("Run: %v %v\n%s", res.Outcome, res.Err, out)
	}
	if calls := script.Calls(); len(calls) != 1 || !slices.Equal(calls[0].Args, []string{"clone", url}) {
		t.Errorf("gopass got %+v", calls)
	}
	mustNotContain(t, token, rig.out.String(), out, previewText(op), strings.Join(res.Changed, "\n"), op.Confirmation().Text)
	if snap := snapshot(t, f.home, f.em); strings.Contains(snap, token) {
		t.Error("the address was saved")
	}
	// gopass failing: the error says so and still hides the address.
	f.gopass.info, f.gopass.err = secrets.StoreInfo{Version: "1.17.4"}, secrets.ErrNoStore
	f.useFakeBin(true, resolvetest.Rule{Args: []string{"clone", url}, Stderr: "fatal: could not read " + url + "\n", Exit: 128})
	env = f.newEnv(nil)
	op, err = prepare(t, f.step(setup.IDSecrets), env, f.detect(setup.IDSecrets, env), f.termAsker("2\n"+url+"\n").ask)
	if err != nil {
		t.Fatal(err)
	}
	f.d.runSetup = (*exec.Cmd).Run
	res, out, _ = runAttended(t, context.Background(), op, pipeWith(t, ""))
	if res.Outcome != setup.Failed || res.Err == nil || !strings.Contains(res.Err.Error(), "ended with an error") {
		t.Fatalf("Run: %v %v", res.Outcome, res.Err)
	}
	mustNotContain(t, token, res.Err.Error())
}

// gopass ends without error but leaves no store: the check after it fails
// the step.
func TestSecretsStoreStillMissingFails(t *testing.T) {
	f := newFixture(t)
	f.noStore()
	f.useFakeBin(true, resolvetest.Rule{Args: []string{"setup"}})
	env := f.newEnv(nil)
	op, err := prepare(t, f.step(setup.IDSecrets), env, f.detect(setup.IDSecrets, env), f.termAsker("1\n").ask)
	if err != nil {
		t.Fatal(err)
	}
	f.d.runSetup = (*exec.Cmd).Run
	res, _, _ := runAttended(t, context.Background(), op, pipeWith(t, ""))
	if res.Outcome != setup.Failed || !strings.Contains(res.Err.Error(), "still") {
		t.Errorf("%v %v", res.Outcome, res.Err)
	}
}

// The store menu and its mistakes, through the runner: skip is a choice
// (exit 0), q quits, end of input quits, three wrong keys skip the step,
// a "no" at the confirmation starts nothing. gopass never starts.
func TestSecretsStoreMenuMistakes(t *testing.T) {
	for _, c := range []struct {
		input  string
		want   setup.Outcome
		quit   bool
		reason string
	}{
		{"s\n", setup.Skipped, false, "skip the gopass store"},
		{"q\n", setup.Skipped, true, "quit"},
		{"", setup.Skipped, true, "quit"},
		{"9\nyes\n\n", setup.Skipped, false, "3 invalid answers"},
		{"1\nn\n", setup.Skipped, false, "you said no"},
		{"1\n\n", setup.Skipped, false, "you said no"},
	} {
		f := newFixture(t)
		f.noStore()
		f.useFakeBin(true)
		r := f.runOnly(attendedRun, nil, c.input, setup.IDSecrets)
		e := r.entry(t, setup.IDSecrets)
		if e.Outcome != c.want || r.rep.Quit != c.quit || !strings.Contains(e.Reason, c.reason) {
			t.Errorf("input %q: %v %q quit %v\n%s", c.input, e.Outcome, e.Reason, r.rep.Quit, r.stderr)
		}
		if r.code != 0 {
			t.Errorf("input %q: exit %d", c.input, r.code)
		}
	}
}

// --yes and --plan never offer the store and never start gopass, through
// the runner (runSetup fails the test if it is called).
func TestSecretsStoreNotOfferedUnattended(t *testing.T) {
	for _, mode := range []runMode{yesRun, planRun, planYesRun} {
		f := newFixture(t)
		f.noStore()
		r := f.runOnly(mode, map[string]string{qSecretsStore: "1", qSecretsClone: "https://example.invalid/x.git"}, "", setup.IDSecrets)
		r.outcome(t, setup.IDSecrets, setup.Skipped)
		if r.code != 0 {
			t.Errorf("mode %d: exit %d", mode, r.code)
		}
		if strings.Contains(r.stdout+r.stderr, "gopass setup now") {
			t.Errorf("mode %d asked for the store:\n%s%s", mode, r.stdout, r.stderr)
		}
	}
}

// The opt-in read test: nothing is decrypted in Detect, --plan or --yes
// (gopass never gets "show"); attended, after a yes, each reference is read
// once with the argv the preview shows, and no value reaches any output.
func TestSecretsReadTest(t *testing.T) {
	const pw, login = "s3cr3t-VALUE-1", "u-SECRET-2"
	f := newFixture(t)
	addRef(t, f, "dev", "DB", "work/db")
	addRef(t, f, "ops", "DB", "work/db") // the same reference: read once
	if err := f.env.Store.SetSecret("dev", "USER", profileRef("work/user", "login")); err != nil {
		t.Fatal(err)
	}
	script := f.useFakeBin(false, resolvetest.Version(), resolvetest.List("work/db", "work/user"),
		resolvetest.Password("work/db", pw), resolvetest.Field("work/user", "login", login))

	env := f.newEnv(nil)
	st := f.detect(setup.IDSecrets, env)
	wantState(t, st, setup.StateDone)
	noShow(t, script, "Detect")
	for _, mode := range []runMode{planRun, yesRun, planYesRun} {
		r := f.runOnly(mode, nil, "", setup.IDSecrets)
		r.outcome(t, setup.IDSecrets, setup.AlreadyDone)
		noShow(t, script, "--plan/--yes")
	}
	// Attended, the answer is no (empty): nothing is read.
	r := f.runOnly(attendedRun, nil, "\n", setup.IDSecrets)
	r.outcome(t, setup.IDSecrets, setup.Skipped)
	noShow(t, script, "an attended run answered no")
	if !strings.Contains(r.stderr, "Try reading 2 secret references now?") {
		t.Errorf("no read offer:\n%s", r.stderr)
	}

	op, err := prepare(t, f.step(setup.IDSecrets), env, st, failAsker{t})
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	noShow(t, script, "Prepare")
	res, out, _ := runAttended(t, context.Background(), op, pipeWith(t, ""))
	if res.Outcome != setup.AlreadyDone || res.Err != nil {
		t.Fatalf("Run: %v %v\n%s", res.Outcome, res.Err, out)
	}
	if strings.Count(out, "readable") != 3 {
		t.Errorf("report:\n%s", out)
	}
	var shows [][]string
	for _, c := range script.Shows() {
		shows = append(shows, c.Args)
	}
	if len(shows) != 2 {
		t.Errorf("%d reads, want 2 (one per distinct reference): %v", len(shows), shows)
	}
	for _, a := range op.Preview() {
		found := false
		for _, c := range script.Calls() {
			found = found || slices.Equal(c.Args, a.Runs[1:])
		}
		if !found {
			t.Errorf("previewed %v, but gopass never got it", a.Runs)
		}
	}
	mustNotContain(t, pw, out, previewText(op), r.stderr, r.stdout)
	mustNotContain(t, login, out, previewText(op), r.stderr, r.stdout)

	// Through the runner with a yes.
	r = f.runOnly(attendedRun, nil, "y\n", setup.IDSecrets)
	r.outcome(t, setup.IDSecrets, setup.AlreadyDone)
	mustNotContain(t, pw, r.stderr, r.stdout)
}

// A reference gopass cannot read: needs a person, with the command, and the
// reason never quotes gopass's output.
func TestSecretsReadTestUnreadable(t *testing.T) {
	f := newFixture(t)
	addRef(t, f, "dev", "DB", "work/db")
	f.useFakeBin(false, resolvetest.Version(), resolvetest.List("work/db"), resolvetest.Locked("work/db"))
	env := f.newEnv(nil)
	op, err := prepare(t, f.step(setup.IDSecrets), env, f.detect(setup.IDSecrets, env), failAsker{t})
	if err != nil {
		t.Fatal(err)
	}
	res, out, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.NeedsPerson || len(res.Leftovers) != 1 || !strings.Contains(res.Leftovers[0].Command, "envmgr secrets check dev --decrypt") {
		t.Errorf("%v %+v\n%s", res.Outcome, res.Leftovers, out)
	}
	if !strings.Contains(out, "UNREADABLE") {
		t.Errorf("%s", out)
	}
}

// A cancelled context at the store menu: the question ends, nothing runs.
func TestSecretsStoreMenuCancelled(t *testing.T) {
	f := newFixture(t)
	f.noStore()
	env := f.newEnv(nil)
	st := f.detect(setup.IDSecrets, env)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.step(setup.IDSecrets).Prepare(ctx, env, st, f.termAsker("1\n").ask)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}
