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
	"github.com/andradev-io/environment-manager/internal/setup"
)

func addSourced(t *testing.T, f *fixture, name, app, env string) {
	t.Helper()
	p := profile.Profile{Name: name, Vars: map[string]string{"A": "1"},
		Source: &profile.Source{Type: profile.SourceConfigServer, Server: "https://config.example.invalid", App: app, Env: env}}
	if err := f.env.Store.Save(p); err != nil {
		t.Fatal(err)
	}
}

func TestProfilesNoneIsSkipped(t *testing.T) {
	f := newFixture(t)
	y := yesEnv(f, nil)
	st := f.detect(setup.IDProfiles, y)
	wantState(t, st, setup.StateTodo)
	_, err := prepare(t, f.step(setup.IDProfiles), y, st, flagAsker(y))
	if !errors.Is(err, setup.ErrSkip) || !strings.Contains(err.Error(), "envmgr set") {
		t.Errorf("%v", err)
	}
}

func TestProfilesStates(t *testing.T) {
	f := newFixture(t)
	if err := f.env.Store.SetVar("dev", "URL", "https://dev.invalid"); err != nil {
		t.Fatal(err)
	}
	y := yesEnv(f, nil)
	st := f.detect(setup.IDProfiles, y)
	wantState(t, st, setup.StateDone)
	if !strings.Contains(findingText(st), "envmgr use dev") {
		t.Errorf("no activation line: %s", findingText(st))
	}

	addSourced(t, f, "remote", "billing", "dev")
	f.keys["billing/dev"] = configsrc.ErrNoKey
	st = f.detect(setup.IDProfiles, y)
	wantState(t, st, setup.StatePartial)
	if !strings.Contains(findingText(st), "envmgr config login --profile remote") || strings.Contains(findingText(st), "--server") {
		t.Errorf("no login fix: %s", findingText(st))
	}
	if op, err := prepare(t, f.step(setup.IDProfiles), y, st, flagAsker(y)); op != nil || err != nil {
		t.Errorf("%v %v", op, err)
	}
	// Through the runner under --yes: a profile without a key is exit 3.
	r := f.run(yesRun, nil, "")
	r.outcome(t, setup.IDProfiles, setup.NeedsPerson)
	if r.code != 3 {
		t.Errorf("exit %d", r.code)
	}

	f.keys["billing/dev"] = context.DeadlineExceeded
	wantState(t, f.detect(setup.IDProfiles, y), setup.StateUnknown)
	f.keys["billing/dev"] = nil
	// A key, but never fetched on this machine: the last part is to do.
	st = f.detect(setup.IDProfiles, y)
	wantState(t, st, setup.StateTodo)
	if !strings.Contains(findingText(st), "not fetched") {
		t.Errorf("%s", findingText(st))
	}
	if _, err := prepare(t, f.step(setup.IDProfiles), y, st, flagAsker(y)); !errors.Is(err, setup.ErrSkip) {
		t.Errorf("--yes on a profile not fetched: %v, want skipped", err)
	}
	if err := (configsrc.Cache{Dir: f.em}).Put("https://config.example.invalid", "billing", "dev", map[string]string{"B": "2"}, fixedNow); err != nil {
		t.Fatal(err)
	}
	wantState(t, f.detect(setup.IDProfiles, y), setup.StateDone)

	if err := os.WriteFile(filepath.Join(f.em, "profiles", "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	st = f.detect(setup.IDProfiles, y)
	wantState(t, st, setup.StatePartial)
	if !strings.Contains(findingText(st), "broken") {
		t.Errorf("%s", findingText(st))
	}
}
