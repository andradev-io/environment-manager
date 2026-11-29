package steps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/setup"
)

type fakeInstaller struct{ calls int }

func (i *fakeInstaller) Prepare(ctx context.Context, env *setup.Env, ask setup.Asker) (setup.Operation, error) {
	i.calls++
	return nil, nil
}

func addRef(t *testing.T, f *fixture, prof, v, path string) {
	t.Helper()
	if err := f.env.Store.SetSecret(prof, v, profile.SecretRef{Provider: profile.ProviderGopass, Path: path}); err != nil {
		t.Fatal(err)
	}
}

func ready(paths ...string) secrets.StoreInfo {
	return secrets.StoreInfo{Executable: "/usr/bin/gopass", Version: "1.17.4", Paths: paths}
}

// Section 5, secrets table: one case per row, with the outcome under --yes.
func TestSecretsTable(t *testing.T) {
	type row struct {
		name    string
		refs    bool
		problem bool
		info    secrets.StoreInfo
		err     error
		restart bool
		install bool
		want    setup.State
		yes     string // "skip", "person", "done", "nil"
	}
	rows := []row{
		{name: "just installed, refs", refs: true, err: secrets.ErrNotInstalled, restart: true, want: setup.StateBlocked},
		{name: "just installed, no refs", err: secrets.ErrNotInstalled, restart: true, want: setup.StateNotApplicable},
		{name: "install offer, no refs", err: secrets.ErrNotInstalled, install: true, want: setup.StateTodo, yes: "skip"},
		{name: "install offer, refs", refs: true, err: secrets.ErrNotInstalled, install: true, want: setup.StateTodo, yes: "person"},
		{name: "no refs, no store", err: secrets.ErrNoStore, info: secrets.StoreInfo{Version: "1.17.4"}, want: setup.StateTodo, yes: "skip"},
		{name: "no refs, not installed", err: secrets.ErrNotInstalled, want: setup.StateNotApplicable},
		{name: "no refs, ready", info: ready(), want: setup.StateNotApplicable},
		{name: "ready, all listed", refs: true, info: ready("work/db"), want: setup.StateDone, yes: "done"},
		{name: "refs, not installed", refs: true, err: secrets.ErrNotInstalled, want: setup.StateBlocked},
		{name: "refs, too old", refs: true, err: secrets.ErrVersion, info: secrets.StoreInfo{Version: "1.10.0"}, want: setup.StateBlocked},
		{name: "refs, unknown version", refs: true, err: secrets.ErrVersion, want: setup.StateBlocked},
		{name: "refs, no store", refs: true, err: secrets.ErrNoStore, info: secrets.StoreInfo{Version: "1.17.4"}, want: setup.StateTodo, yes: "person"},
		{name: "missing ref", refs: true, info: ready("other"), want: setup.StatePartial, yes: "nil"},
		{name: "problem", problem: true, info: ready(), want: setup.StatePartial, yes: "nil"},
		{name: "failed", refs: true, err: errors.New("boom"), want: setup.StateUnknown, yes: "nil"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			f := newFixture(t)
			if r.refs {
				addRef(t, f, "dev", "DB", "work/db")
			}
			if r.problem {
				if err := os.MkdirAll(filepath.Join(f.em, "profiles"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(f.em, "profiles", "broken.json"), []byte("{not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f.gopass.info, f.gopass.err = r.info, r.err
			inst := &fakeInstaller{}
			if r.install {
				f.d.o.GopassInstaller = inst
			}
			env := yesEnv(f, nil)
			if r.restart {
				env.Restarts = []setup.Restart{{Kind: setup.RestartTerminal, Tools: []string{"gopass"}}}
			}
			before := snapshot(t, f.home, f.em)
			st := f.detect(setup.IDSecrets, env)
			wantState(t, st, r.want)
			if r.problem && !strings.Contains(findingText(st), "broken.json") {
				t.Errorf("the problem profile is not named: %s", findingText(st))
			}
			if st.State != setup.StateBlocked && st.State != setup.StateNotApplicable {
				op, err := prepare(t, f.step(setup.IDSecrets), env, st, flagAsker(env))
				if op != nil {
					t.Fatal("the secrets step returned an operation in phase 3")
				}
				switch r.yes {
				case "skip":
					if !errors.Is(err, setup.ErrSkip) {
						t.Errorf("--yes: %v, want skip", err)
					}
				case "person":
					if !isPersonNeeded(err) {
						t.Errorf("--yes: %v, want needs a person", err)
					}
				case "done", "nil":
					if err != nil {
						t.Errorf("--yes: %v", err)
					}
				}
			}
			if inst.calls != 0 {
				t.Error("the installer was asked under --yes")
			}
			if _, v := f.gopass.counts(); v != 0 {
				t.Error("something was decrypted")
			}
			if snapshot(t, f.home, f.em) != before {
				t.Error("files changed")
			}
		})
	}
}

// Under --yes any profile that does not load makes the step need a person
// (exit 3), whatever row matched.
func TestSecretsProblemsGiveExit3(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.em, "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.em, "profiles", "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := f.run(yesRun, nil, "")
	r.outcome(t, setup.IDSecrets, setup.NeedsPerson)
	if r.code != 3 {
		t.Errorf("exit %d", r.code)
	}
}

// Elevated, programs not allowed: gopass is not run at all.
func TestSecretsNotRunWhenProgramsNotAllowed(t *testing.T) {
	f := newFixture(t)
	addRef(t, f, "dev", "DB", "work/db")
	env := yesEnv(f, nil)
	env.ProgramsNotAllowed = true
	st := f.detect(setup.IDSecrets, env)
	wantState(t, st, setup.StateUnknown)
	if p, _ := f.gopass.counts(); p != 0 {
		t.Error("gopass ran")
	}
}

func findingText(st setup.Status) string {
	var b strings.Builder
	for _, f := range st.Findings {
		b.WriteString(f.Item + " " + f.Detail + " " + f.Fix + "\n")
	}
	return b.String()
}
