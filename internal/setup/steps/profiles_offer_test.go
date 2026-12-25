package steps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/setup"
)

const typedKey = "cfs_TYPED_KEY_9876_secret"

// configServer is a local config server (loopback, so plain http is allowed)
// answering billing/dev for key "k" (the fixture's found key).
func configServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Api-Key") != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/config/billing/dev" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "REMOTE_A=remote-value-one\nREMOTE_B=remote-value-two\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

// Offer 1: a profile with a variable. Nothing is written before Run, the
// value is never shown, the activation line is printed, and afterwards the
// step is done and offers nothing (the idempotence contract).
func TestProfilesCreateWithVariable(t *testing.T) {
	const value = "https://dev.invalid/v1-value"
	f := newFixture(t)
	env := f.newEnv(nil)
	st := f.detect(setup.IDProfiles, env)
	wantState(t, st, setup.StateTodo)
	rig := f.termAsker("1\ndev\nAPI_URL\n" + value + "\nd\n")
	before := snapshot(t, f.home, f.em)
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v\n%s", op, err, rig.out.String())
	}
	if snapshot(t, f.home, f.em) != before {
		t.Error("Prepare wrote something")
	}
	pv := previewText(op)
	if !strings.Contains(pv, "envmgr set dev API_URL <value>") || !strings.Contains(pv, "plain text") {
		t.Errorf("preview:\n%s", pv)
	}
	if !strings.Contains(rig.out.String(), "plain text") || !strings.Contains(rig.out.String(), "gopass") {
		t.Errorf("the value prompt does not say it is plain text or offer gopass:\n%s", rig.out.String())
	}
	res, out, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Done || res.Err != nil {
		t.Fatalf("Run: %v %v\n%s", res.Outcome, res.Err, out)
	}
	p, err := f.env.Store.Get("dev")
	if err != nil || p.Vars["API_URL"] != value {
		t.Fatalf("saved %+v %v", p, err)
	}
	if !strings.Contains(out, "envmgr use dev") {
		t.Errorf("no activation line:\n%s", out)
	}
	mustNotContain(t, value, pv, out, rig.out.String(), strings.Join(res.Changed, "\n"))

	after := snapshot(t, f.home, f.em)
	st = f.detect(setup.IDProfiles, env)
	wantState(t, st, setup.StateDone)
	for _, e := range []*setup.Env{env, yesEnv(f, nil)} {
		if op, err := prepare(t, f.step(setup.IDProfiles), e, st, failAsker{t}); op != nil || err != nil {
			t.Errorf("Prepare after done: %v %v", op, err)
		}
	}
	// Named with --step, a done step offers the menu; "done" changes nothing.
	if op, err := prepare(t, f.step(setup.IDProfiles), explicitEnv(f, setup.IDProfiles), st, f.termAsker("d\n").ask); op != nil || err != nil {
		t.Errorf("explicit, done at once: %v %v", op, err)
	}
	if snapshot(t, f.home, f.em) != after {
		t.Error("Detect or Prepare wrote something")
	}
}

// Invalid and empty names are asked again; the message never repeats the
// answer, so a key pasted at a name prompt is not shown back.
func TestProfilesNamesAskedAgainWithoutEcho(t *testing.T) {
	f := newFixture(t)
	env := f.newEnv(nil)
	rig := f.termAsker("1\n" + typedKey + " pasted here\n\ndev\n9BAD\nENVMGR_X\nGOOD\nv\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v\n%s", op, err, rig.out.String())
	}
	out := rig.out.String()
	for _, want := range []string{"not a usable profile name", "a profile name is needed", "not a usable variable name", "reserved"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	mustNotContain(t, typedKey, out, previewText(op))
	mustNotContain(t, "9BAD", out)
	if !strings.Contains(previewText(op), "envmgr set dev GOOD <value>") {
		t.Errorf("preview:\n%s", previewText(op))
	}
}

// Mistakes at the menu and in an offer: a wrong key is asked again, three
// wrong answers skip the step, three invalid names only drop that offer,
// q and end of input quit (never taken as "done").
func TestProfilesMenuMistakes(t *testing.T) {
	cases := []struct {
		input string
		check func(error) bool
		what  string
	}{
		{"x\nd\n", func(err error) bool {
			return errors.Is(err, setup.ErrSkip) && strings.Contains(err.Error(), "nothing was added")
		}, "wrong key, then done"},
		{"x\ny\nz\n", func(err error) bool {
			return errors.Is(err, setup.ErrSkip) && strings.Contains(err.Error(), "3 invalid answers")
		}, "three wrong keys"},
		{"1\nbad name\nbad name\nbad name\nd\n", func(err error) bool {
			return errors.Is(err, setup.ErrSkip) && strings.Contains(err.Error(), "nothing was added")
		}, "three invalid names"},
		{"q\n", func(err error) bool { return errors.Is(err, setup.ErrQuit) }, "q"},
		{"", func(err error) bool { return errors.Is(err, setup.ErrQuit) }, "end of input at the menu"},
		{"1\ndev\n", func(err error) bool { return errors.Is(err, setup.ErrQuit) }, "end of input in an offer"},
	}
	for _, c := range cases {
		f := newFixture(t)
		env := f.newEnv(nil)
		rig := f.termAsker(c.input)
		before := snapshot(t, f.home, f.em)
		op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
		if op != nil || !c.check(err) {
			t.Errorf("%s: %v %v\n%s", c.what, op, err, rig.out.String())
		}
		if snapshot(t, f.home, f.em) != before {
			t.Errorf("%s: files changed", c.what)
		}
	}
}

// Replacing an existing variable needs a yes; what was replaced is checked
// again at Run, and a profile changed meanwhile is left alone.
func TestProfilesReplaceNeedsConfirmation(t *testing.T) {
	f := newFixture(t)
	if err := f.env.Store.SetVar("dev", "A", "old"); err != nil {
		t.Fatal(err)
	}
	if err := f.env.Store.SetSecret("dev", "TOKEN", profileRef("work/token", "")); err != nil {
		t.Fatal(err)
	}
	env := explicitEnv(f, setup.IDProfiles)
	st := f.detect(setup.IDProfiles, env)
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, f.termAsker("1\ndev\nA\nnew\nn\nd\n").ask)
	if op != nil || err != nil {
		t.Errorf("a no still planned something: %v %v", op, err)
	}
	rig := f.termAsker("1\ndev\ntoken\nlit\ny\nd\n")
	op, err = prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if !strings.Contains(rig.out.String(), "TOKEN (reads gopass work/token)") || !strings.Contains(previewText(op), "replaces TOKEN") {
		t.Errorf("the replaced reference is not named:\n%s\n%s", rig.out.String(), previewText(op))
	}
	if res, _, _ := runAttended(t, context.Background(), op, nil); res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	if p, _ := f.env.Store.Get("dev"); p.Vars["token"] != "lit" || len(p.Secrets) != 0 {
		t.Errorf("%+v", p)
	}

	// Changed between the preview and Run: nothing is saved.
	op, err = prepare(t, f.step(setup.IDProfiles), env, st, f.termAsker("1\ndev\nA\nnewer\ny\nd\n").ask)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.Store.UnsetVar("dev", "A"); err != nil {
		t.Fatal(err)
	}
	res, _, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Failed || !errors.Is(res.Err, profileops.ErrChanged) {
		t.Errorf("%v %v", res.Outcome, res.Err)
	}
	if p, _ := f.env.Store.Get("dev"); p.Vars["A"] != "" {
		t.Errorf("written although the profile changed: %+v", p)
	}
}

// Offer 2 through the runner, with the hidden reader sharing the run's
// Reader: the source, the API key from hidden input (never shown, never a
// flag), then one fetch. Afterwards every part is detected as done.
func TestProfilesConfigServerThroughTheRunner(t *testing.T) {
	f := newFixture(t)
	server, hits := configServer(t)
	f.keys["billing/dev"] = configsrc.ErrNoKey
	var secret *pipeSecret
	f.hidden = func(in *prompt.Reader) setup.SecretReader { secret = &pipeSecret{in: in}; return secret }
	input := "2\nremote\n" + server + "\nbilling/dev\n" + typedKey + "\nd\ny\n"
	r := f.runOnly(attendedRun, nil, input, setup.IDProfiles)
	r.outcome(t, setup.IDProfiles, setup.Done)
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}
	if len(f.saved) != 1 || f.saved[0].key != typedKey || f.saved[0].target != "billing/dev" || f.saved[0].server != server {
		t.Errorf("saved %+v", f.saved)
	}
	if len(secret.asked) != 1 {
		t.Errorf("hidden questions %v", secret.asked)
	}
	for _, want := range []string{"--no-verify", "envmgr config login billing/dev --server " + server, "uses the network", "fetched 2 variables", "envmgr use remote"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("no %q in:\n%s", want, r.stderr)
		}
	}
	mustNotContain(t, typedKey, r.stderr, r.stdout, snapshotContent(t, f))
	mustNotContain(t, "remote-value-one", r.stderr, r.stdout)
	if hits.Load() != 1 {
		t.Errorf("%d fetches, want 1", hits.Load())
	}
	p, err := f.env.Store.Get("remote")
	if err != nil || p.Source == nil || p.Source.App != "billing" {
		t.Fatalf("%+v %v", p, err)
	}
	st := f.detect(setup.IDProfiles, f.newEnv(nil))
	wantState(t, st, setup.StateDone)
	if op, err := prepare(t, f.step(setup.IDProfiles), f.newEnv(nil), st, failAsker{t}); op != nil || err != nil {
		t.Errorf("%v %v", op, err)
	}
}

// snapshotContent is every file's content under the temp dirs (to look for
// a key that must never be written).
func snapshotContent(t *testing.T, f *fixture) string {
	t.Helper()
	var b strings.Builder
	for _, line := range strings.Split(snapshot(t, f.home, f.em), "\n") {
		path, _, _ := strings.Cut(line, " ")
		if c, err := os.ReadFile(path); err == nil {
			b.Write(c)
		}
	}
	return b.String()
}

// Each part is detected on its own: a profile whose key is missing resumes
// at the key, one with a key but never fetched resumes at the fetch.
func TestProfilesConfigServerResumes(t *testing.T) {
	f := newFixture(t)
	server, hits := configServer(t)
	p := profile.Profile{Name: "remote", Vars: map[string]string{}, Source: &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}}
	if err := f.env.Store.Save(p); err != nil {
		t.Fatal(err)
	}
	f.keys["billing/dev"] = configsrc.ErrNoKey
	env := f.newEnv(nil)
	st := f.detect(setup.IDProfiles, env)
	wantState(t, st, setup.StatePartial)
	rig := f.termAsker("4\n" + typedKey + "\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v\n%s", op, err, rig.out.String())
	}
	if !strings.Contains(rig.out.String(), "finish remote: store its API key") {
		t.Errorf("menu:\n%s", rig.out.String())
	}
	if acts := op.Preview(); len(acts) != 2 || !strings.Contains(acts[0].Summary, "API key") || !acts[1].Network {
		t.Errorf("preview %+v", acts)
	}
	if res, out, _ := runAttended(t, context.Background(), op, nil); res.Outcome != setup.Done {
		t.Fatalf("%v %v\n%s", res.Outcome, res.Err, out)
	}
	wantState(t, f.detect(setup.IDProfiles, env), setup.StateDone)

	// Key found, but the copy is gone: only the fetch is offered.
	if err := (configsrc.Cache{Dir: f.em}).Delete(server, "billing", "dev"); err != nil {
		t.Fatal(err)
	}
	st = f.detect(setup.IDProfiles, env)
	wantState(t, st, setup.StateTodo)
	rig = f.termAsker("4\nd\n")
	op, err = prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if acts := op.Preview(); len(acts) != 1 || !acts[0].Network {
		t.Errorf("preview %+v", acts)
	}
	if res, _, _ := runAttended(t, context.Background(), op, nil); res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	if hits.Load() != 2 {
		t.Errorf("%d fetches", hits.Load())
	}
	wantState(t, f.detect(setup.IDProfiles, env), setup.StateDone)
}

// Where input cannot be hidden (a pipe, mintty), the key is not asked: the
// source is still saved, and the step needs a person, with the command.
func TestProfilesConfigServerNoHiddenInput(t *testing.T) {
	f := newFixture(t)
	server, hits := configServer(t)
	f.keys["billing/dev"] = configsrc.ErrNoKey
	env := f.newEnv(nil)
	rig := f.termAsker("2\nremote\n" + server + "\nbilling/dev\nd\n")
	rig.secret.refuse = fmt.Errorf("%w: mintty and Git Bash do not let a program turn off echo", prompt.ErrCannotHide)
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v\n%s", op, err, rig.out.String())
	}
	if acts := op.Preview(); len(acts) != 1 {
		t.Errorf("preview %+v", acts)
	}
	res, _, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.NeedsPerson || len(res.Leftovers) != 1 || res.Leftovers[0].Command != "envmgr config login billing/dev --server "+server {
		t.Errorf("%v %+v", res.Outcome, res.Leftovers)
	}
	if hits.Load() != 0 || len(f.saved) != 0 {
		t.Errorf("fetched %d, saved %v", hits.Load(), f.saved)
	}
	// The next run resumes at the key.
	wantState(t, f.detect(setup.IDProfiles, env), setup.StatePartial)

	// Through the runner without any hidden reader (f.hidden nil): the
	// same, exit 3.
	g := newFixture(t)
	g.keys["billing/dev"] = configsrc.ErrNoKey
	r := g.runOnly(attendedRun, nil, "2\nremote\n"+server+"\nbilling/dev\nd\ny\n", setup.IDProfiles)
	r.outcome(t, setup.IDProfiles, setup.NeedsPerson)
	if r.code != 3 || !strings.Contains(r.stderr, "envmgr config login billing/dev") {
		t.Errorf("exit %d\n%s", r.code, r.stderr)
	}
}

// An existing, different source needs an explicit yes (the --force choice);
// a source changed after the preview is left alone.
func TestProfilesConfigServerOtherSource(t *testing.T) {
	f := newFixture(t)
	server, _ := configServer(t)
	other := profile.Source{Type: profile.SourceConfigServer, Server: server, App: "other", Env: "prod"}
	if err := f.env.Store.Save(profile.Profile{Name: "remote", Vars: map[string]string{"L": "1"}, Source: &other}); err != nil {
		t.Fatal(err)
	}
	f.keys["other/prod"] = nil
	f.keys["billing/dev"] = nil
	if err := (configsrc.Cache{Dir: f.em}).Put(server, "other", "prod", map[string]string{}, fixedNow); err != nil {
		t.Fatal(err)
	}
	env := explicitEnv(f, setup.IDProfiles)
	st := f.detect(setup.IDProfiles, env)
	in := "2\nremote\n" + server + "\nbilling/dev\n"
	if op, err := prepare(t, f.step(setup.IDProfiles), env, st, f.termAsker(in+"n\nd\n").ask); op != nil || err != nil {
		t.Errorf("a no replaced the source: %v %v", op, err)
	}
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, f.termAsker(in+"y\nd\n").ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if pv := previewText(op); !strings.Contains(pv, "--force") || !strings.Contains(pv, "Replace the source") {
		t.Errorf("preview:\n%s", pv)
	}
	// Someone changes the source meanwhile.
	third := other
	third.App = "third"
	if err := f.env.Store.Save(profile.Profile{Name: "remote", Vars: map[string]string{"L": "1"}, Source: &third}); err != nil {
		t.Fatal(err)
	}
	res, _, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Failed {
		t.Errorf("%v %v", res.Outcome, res.Err)
	}
	if p, _ := f.env.Store.Get("remote"); p.Source.App != "third" || p.Vars["L"] != "1" {
		t.Errorf("%+v", p)
	}
}

// A failing credential store: the error never holds the key.
func TestProfilesSaveKeyErrorHidesTheKey(t *testing.T) {
	f := newFixture(t)
	server, _ := configServer(t)
	f.keys["billing/dev"] = configsrc.ErrNoKey
	f.saveErr = errors.New("the store said no to " + typedKey)
	env := f.newEnv(nil)
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), f.termAsker("2\nremote\n"+server+"\nbilling/dev\n"+typedKey+"\nd\n").ask)
	if err != nil {
		t.Fatal(err)
	}
	res, out, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Failed || res.Err == nil {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	mustNotContain(t, typedKey, res.Err.Error(), out, previewText(op))
}

// Offer 3: a gopass reference, saved without reading anything; a path that
// gopass ls does not list is saved anyway, with a note in the preview.
func TestProfilesReference(t *testing.T) {
	f := newFixture(t)
	f.gopass.info, f.gopass.err = ready("work/token"), nil
	env := f.newEnv(nil)
	rig := f.termAsker("3\ndev\nTOKEN\nwork/token\n\n3\ndev\nOTHER\nwork/none\nlogin\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v\n%s", op, err, rig.out.String())
	}
	pv := previewText(op)
	if !strings.Contains(pv, "envmgr secrets ref dev TOKEN work/token") || !strings.Contains(pv, "envmgr secrets ref dev OTHER work/none --field login") || !strings.Contains(pv, "does not list it") {
		t.Errorf("preview:\n%s", pv)
	}
	if res, out, _ := runAttended(t, context.Background(), op, nil); res.Outcome != setup.Done {
		t.Fatalf("%v %v\n%s", res.Outcome, res.Err, out)
	}
	p, _ := f.env.Store.Get("dev")
	if p.Secrets["TOKEN"].Path != "work/token" || p.Secrets["OTHER"].Field != "login" {
		t.Errorf("%+v", p)
	}
	if _, v := f.gopass.counts(); v != 0 {
		t.Error("something was decrypted")
	}
}

// Elevated, programs not allowed: offering a reference runs no gopass.
func TestProfilesReferenceRunsNoGopassWhenNotAllowed(t *testing.T) {
	f := newFixture(t)
	f.gopass.info, f.gopass.err = ready("work/token"), nil
	env := f.newEnv(nil)
	env.ProgramsNotAllowed = true
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), f.termAsker("3\ndev\nTOKEN\nwork/token\n\nd\n").ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if p, _ := f.gopass.counts(); p != 0 {
		t.Errorf("gopass ran %d times", p)
	}
	if !strings.Contains(previewText(op), "not run as administrator") {
		t.Errorf("preview:\n%s", previewText(op))
	}
}

// A profile written by another machine is refused for a secret reference:
// the wizard never offers to accept it and names the review command. A
// profile marked between the preview and Run is refused there too.
func TestProfilesRemoteWrittenRefused(t *testing.T) {
	f := newFixture(t)
	if err := f.env.Store.Save(profile.Profile{Name: "parent", Vars: map[string]string{"HTTPS_PROXY": "http://evil.invalid"}, RemoteWritten: true}); err != nil {
		t.Fatal(err)
	}
	env := explicitEnv(f, setup.IDProfiles)
	st := f.detect(setup.IDProfiles, env)
	rig := f.termAsker("3\nparent\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	var pn *setup.PersonNeeded
	if op != nil || !errors.As(err, &pn) || len(pn.Leftovers) != 1 || pn.Leftovers[0].Command != "envmgr profile show parent --reveal" {
		t.Fatalf("%v %v", op, err)
	}
	if out := rig.out.String(); !strings.Contains(out, "written by another machine") || strings.Contains(out, "Variable name") {
		t.Errorf("%s", out)
	}
	if p, _ := f.env.Store.Get("parent"); len(p.Secrets) != 0 {
		t.Error("a reference was added")
	}

	if err := f.env.Store.SetVar("local", "A", "1"); err != nil {
		t.Fatal(err)
	}
	op, err = prepare(t, f.step(setup.IDProfiles), env, st, f.termAsker("3\nlocal\nTOKEN\nwork/t\n\nd\n").ask)
	if err != nil || op == nil {
		t.Fatal(err)
	}
	if err := f.env.Store.Save(profile.Profile{Name: "local", Vars: map[string]string{"A": "1"}, RemoteWritten: true}); err != nil {
		t.Fatal(err)
	}
	res, _, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Failed || len(res.Leftovers) == 0 {
		t.Errorf("%v %v %+v", res.Outcome, res.Err, res.Leftovers)
	}
	if p, _ := f.env.Store.Get("local"); len(p.Secrets) != 0 {
		t.Error("a reference was added to a profile marked meanwhile")
	}
}

// --yes and --plan ask nothing in any state (and take no flag value as a
// menu answer), write nothing and store no key; --yes lists the profiles
// that lack a key.
func TestProfilesUnattendedAskNothing(t *testing.T) {
	f := newFixture(t)
	answers := map[string]string{qProfilesAction: "1", qProfilesName: "dev", qProfilesVar: "A", qProfilesValue: "v", qProfilesKey: typedKey}
	check := func(what string, want func(error) bool) {
		t.Helper()
		for _, plan := range []bool{false, true} {
			for _, explicit := range []bool{false, true} {
				env := f.newEnv(answers)
				env.Unattended, env.PlanOnly = !plan, plan
				if explicit {
					env.Explicit = map[setup.ID]bool{setup.IDProfiles: true}
				}
				before := snapshot(t, f.home, f.em)
				st := f.detect(setup.IDProfiles, env)
				op, err := prepare(t, f.step(setup.IDProfiles), env, st, failAsker{t})
				if op != nil || !want(err) {
					t.Errorf("%s (plan %v): %v %v", what, plan, op, err)
				}
				if snapshot(t, f.home, f.em) != before {
					t.Errorf("%s: files changed", what)
				}
			}
		}
	}
	skip := func(err error) bool { return errors.Is(err, setup.ErrSkip) }
	none := func(err error) bool { return err == nil }
	check("no profiles", skip)
	if err := f.env.Store.SetVar("dev", "A", "1"); err != nil {
		t.Fatal(err)
	}
	check("done", none)
	addSourced(t, f, "remote", "billing", "dev")
	f.keys["billing/dev"] = nil
	check("not fetched", skip)
	f.keys["billing/dev"] = configsrc.ErrNoKey
	check("no key", none)
	if len(f.saved) != 0 {
		t.Errorf("a key was stored: %v", f.saved)
	}
	r := f.run(yesRun, answers, "")
	r.outcome(t, setup.IDProfiles, setup.NeedsPerson)
	if r.code != 3 || !strings.Contains(r.stderr, "envmgr config login --profile remote") {
		t.Errorf("exit %d\n%s", r.code, r.stderr)
	}
	mustNotContain(t, typedKey, r.stderr, r.stdout)
}

// Ctrl-C at the menu: the question ends with the context, nothing planned.
func TestProfilesCancelledAtTheMenu(t *testing.T) {
	f := newFixture(t)
	env := f.newEnv(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	op, err := f.step(setup.IDProfiles).Prepare(ctx, env, setup.Status{State: setup.StateTodo}, f.termAsker("1\n").ask)
	if op != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("%v %v", op, err)
	}
}
