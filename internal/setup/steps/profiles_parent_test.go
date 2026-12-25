package steps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// saveParentSourced writes a profile whose source a parent set (marked:
// not accepted yet), as config.attach leaves it.
func saveParentSourced(t *testing.T, f *fixture, name string, src profile.Source, marked bool) {
	t.Helper()
	p := profile.Profile{Name: name, Vars: map[string]string{"HTTPS_PROXY": "http://parent.invalid:3128"}}
	p.AttachSource(src, true)
	p.RemoteWritten = marked
	if err := f.env.Store.Save(p); err != nil {
		t.Fatal(err)
	}
}

// noFindKey makes any call of the wizard's key lookup fail the test: a
// source a parent set is judged by its login record only.
func noFindKey(t *testing.T, f *fixture) {
	t.Helper()
	f.d.findKey = func(_ context.Context, server, app, env string) (string, string, error) {
		t.Errorf("the key lookup ran for %s/%s", app, env)
		return "", "", configsrc.ErrNoKey
	}
}

func statusFiles(t *testing.T, f *fixture) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(f.em, "cache", "config", "*.status.json"))
	return m
}

// The check reads the login record of exactly the account for a parent-set
// source ($ENVMGR_CONFIG_API_KEY and a server-wide key never count), names
// `config login --profile` and `config accept`, and resumable lists none.
func TestProfilesParentSourceFindings(t *testing.T) {
	f := newFixture(t)
	noFindKey(t, f)
	f.env.Environ = withEnv(f.env.Environ, configsrc.EnvAPIKey, "env-key-never-used")
	server, hits := configServer(t)
	src := profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}
	saveParentSourced(t, f, "remote", src, true)
	if err := configsrc.RecordLogin(f.em, server, "", "", fixedNow, 0); err != nil { // a server-wide login
		t.Fatal(err)
	}
	env := f.newEnv(nil)
	st := f.detect(setup.IDProfiles, env)
	wantState(t, st, setup.StatePartial)
	text := findingText(st)
	for _, want := range []string{"set by your parent; key for exactly billing/dev: missing; not accepted (`envmgr config accept remote`)", "envmgr config login --profile remote"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "--server") {
		t.Fatalf("a hint holds the server:\n%s", text)
	}
	if got := (&Profiles{d: f.d}).resumable(context.Background(), env); len(got) != 0 {
		t.Fatalf("resumable lists a parent-set source: %+v", got)
	}

	// With the login record of exactly the account: stored; still waits for accept.
	if err := profileops.RecordSavedKey(f.em, server, "billing", "dev"); err != nil {
		t.Fatal(err)
	}
	st = f.detect(setup.IDProfiles, env)
	text = findingText(st)
	if !strings.Contains(text, "key for exactly billing/dev: stored; not accepted") || !strings.Contains(text, "envmgr config accept remote") || !strings.Contains(st.Summary, "config accept") {
		t.Fatalf("stored:\n%s\n%s", st.Summary, text)
	}
	// Accepted: done; the wizard still never fetches it.
	p, _ := f.env.Store.Get("remote")
	p.AcceptParentValues()
	if err := f.env.Store.Save(p); err != nil {
		t.Fatal(err)
	}
	st = f.detect(setup.IDProfiles, env)
	if !strings.Contains(findingText(st), "key for exactly billing/dev: stored; accepted") {
		t.Fatalf("accepted:\n%s", findingText(st))
	}
	if got := (&Profiles{d: f.d}).resumable(context.Background(), env); len(got) != 0 || hits.Load() != 0 {
		t.Fatalf("resumable %+v, hits %d", got, hits.Load())
	}
}

// KeepSame over an equal parent-set source: no key question, no key lookup,
// no verify, nothing recorded, the hint; another source while the profile is
// marked: the ParentValuesError text and no source change (G3-20).
func TestProfilesParentSourceOffer(t *testing.T) {
	f := newFixture(t)
	noFindKey(t, f)
	server, hits := configServer(t)
	src := profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}
	saveParentSourced(t, f, "remote", src, true)
	before, _ := os.ReadFile(filepath.Join(f.em, "profiles", "remote.json"))
	env := explicitEnv(f, setup.IDProfiles)
	st := f.detect(setup.IDProfiles, env)

	rig := f.termAsker("2\nremote\n" + server + "\nbilling/dev\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	if op != nil {
		t.Fatalf("planned %v", previewText(op))
	}
	var pn *setup.PersonNeeded
	if err != nil && !errors.As(err, &pn) {
		t.Fatalf("%v", err)
	}
	out := rig.out.String()
	want := "the source of remote was set by your parent; it uses only a key stored for exactly billing/dev on its server; let it fetch with `envmgr config login --profile remote` and `envmgr config accept remote`"
	if !strings.Contains(out, want) {
		t.Fatalf("no hint:\n%s", out)
	}
	if strings.Contains(out, "API key for") || strings.Contains(out, "profile add") || strings.Contains(out, "--force") {
		t.Fatalf("asked for a key or offered adoption:\n%s", out)
	}
	if rig.secret != nil && len(rig.secret.asked) != 0 {
		t.Fatalf("a key was asked: %v", rig.secret.asked)
	}

	// Another source while marked: refused at plan time with the same text as SetSource.
	rig = f.termAsker("2\nremote\n" + server + "\nother/prod\nd\n")
	op, err = prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	if op != nil {
		t.Fatalf("planned %v", previewText(op))
	}
	if err != nil && !errors.As(err, &pn) {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(rig.out.String(), (&profileops.ParentValuesError{Profile: "remote"}).Error()) {
		t.Fatalf("no ParentValuesError text:\n%s", rig.out.String())
	}

	after, _ := os.ReadFile(filepath.Join(f.em, "profiles", "remote.json"))
	if string(before) != string(after) || hits.Load() != 0 || len(f.saved) != 0 || len(statusFiles(t, f)) != 0 {
		t.Fatalf("changed: %v, hits %d, saved %v, status %v", string(before) != string(after), hits.Load(), f.saved, statusFiles(t, f))
	}
}

// A profile that already holds the typed source gets `config login
// --profile` as its leftover; a new profile gets the typed full form (the
// profile does not hold the source yet, so --profile would refuse it).
func TestProfilesLeftoverLoginCommand(t *testing.T) {
	f := newFixture(t)
	server, _ := configServer(t)
	f.keys["billing/dev"] = configsrc.ErrNoKey
	addSourcedAt(t, f, "held", server)
	env := explicitEnv(f, setup.IDProfiles)
	st := f.detect(setup.IDProfiles, env)
	rig := f.termAsker("2\nheld\n" + server + "\nbilling/dev\n\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	var pn *setup.PersonNeeded
	if op != nil || err == nil || !errors.As(err, &pn) || len(pn.Leftovers) != 1 || pn.Leftovers[0].Command != "envmgr config login --profile held" {
		t.Fatalf("held: %v %v %+v", op, err, pn)
	}

	g := newFixture(t)
	g.keys["billing/dev"] = configsrc.ErrNoKey
	env = explicitEnv(g, setup.IDProfiles)
	st = g.detect(setup.IDProfiles, env)
	rig = g.termAsker("2\nfresh\n" + server + "\nbilling/dev\n\nd\ny\n")
	op, err = prepare(t, g.step(setup.IDProfiles), env, st, rig.ask)
	if err != nil || op == nil {
		t.Fatalf("fresh: %v %v", op, err)
	}
	left := op.(*profilesOp).leftovers()
	if len(left) != 1 || left[0].Command != "envmgr config login billing/dev --server "+server {
		t.Fatalf("fresh leftovers %+v", left)
	}
}

// The Options.SaveKey seam replaces the credential-store write only: the
// login record is still written, so a person-set key save of account A
// opens the gate of a parent-set source of A.
func TestOptionsSaveKeyStillRecordsTheLogin(t *testing.T) {
	home := t.TempDir()
	var stored []string
	d := newDeps(Options{SaveKey: func(server, app, env, key string) error {
		stored = append(stored, server+"|"+app+"/"+env)
		return nil
	}})
	if err := d.saveKey(home, "https://a.test", "billing", "dev", "k"); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || !configsrc.LoginRecorded(home, "https://a.test", "billing", "dev") {
		t.Fatalf("stored %v, gate %v", stored, configsrc.LoginRecorded(home, "https://a.test", "billing", "dev"))
	}
}

func addSourcedAt(t *testing.T, f *fixture, name, server string) {
	t.Helper()
	p := profile.Profile{Name: name, Vars: map[string]string{"A": "1"},
		Source: &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}}
	if err := f.env.Store.Save(p); err != nil {
		t.Fatal(err)
	}
}

// A secret reference on a profile whose source the parent set: the note and
// the leftover point to `envmgr config accept`, never to
// --accept-parent-values, which is refused for such a profile (G3-21).
func TestProfilesReferenceOnParentSourceAdvisesConfigAccept(t *testing.T) {
	f := newFixture(t)
	src := profile.Source{Type: profile.SourceConfigServer, Server: "https://cfg.invalid", App: "billing", Env: "dev"}
	saveParentSourced(t, f, "remote", src, true)
	env := explicitEnv(f, setup.IDProfiles)
	st := f.detect(setup.IDProfiles, env)
	rig := f.termAsker("3\nremote\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, st, rig.ask)
	var pn *setup.PersonNeeded
	if op != nil || !errors.As(err, &pn) || len(pn.Leftovers) != 1 || pn.Leftovers[0].Command != "envmgr config accept remote" {
		t.Fatalf("%v %v", op, err)
	}
	out := rig.out.String()
	if strings.Contains(out, "--accept-parent-values") || !strings.Contains(out, "`envmgr config accept remote` first, then add the reference") {
		t.Errorf("%s", out)
	}
	if p, _ := f.env.Store.Get("remote"); len(p.Secrets) != 0 || !p.RemoteWritten {
		t.Errorf("%+v", p)
	}
}
