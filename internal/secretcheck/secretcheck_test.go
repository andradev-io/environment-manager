package secretcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

func TestStatusStates(t *testing.T) {
	cases := []struct {
		name    string
		info    secrets.StoreInfo
		err     error
		want    State
		secrets int
	}{
		{"ready", secrets.StoreInfo{Executable: "/x/gopass", Version: "1.17.4", Paths: []string{"a", "b"}}, nil, Ready, 2},
		{"ready and empty", secrets.StoreInfo{Executable: "/x/gopass", Version: "1.17.4", Paths: []string{}}, nil, Ready, 0},
		{"not installed", secrets.StoreInfo{}, fmt.Errorf("x: %w", secrets.ErrNotInstalled), NotInstalled, 0},
		{"unparseable version", secrets.StoreInfo{Executable: "/x/gopass"}, fmt.Errorf("x: %w", secrets.ErrVersion), UnknownVersion, 0},
		{"too old", secrets.StoreInfo{Executable: "/x/gopass", Version: "1.16.2"}, fmt.Errorf("x: %w", secrets.ErrVersion), TooOld, 0},
		{"no store", secrets.StoreInfo{Executable: "/x/gopass", Version: "1.17.4"}, fmt.Errorf("x: %w", secrets.ErrNoStore), NoStore, 0},
		{"listing failed", secrets.StoreInfo{Executable: "/x/gopass", Version: "1.17.4"}, fmt.Errorf("x: %w", secrets.ErrReadFailed), Failed, 0},
		{"timeout", secrets.StoreInfo{Executable: "/x/gopass"}, fmt.Errorf("x: %w", secrets.ErrTimeout), Failed, 0},
		{"budget", secrets.StoreInfo{Executable: "/x/gopass"}, fmt.Errorf("x: %w", secrets.ErrBatchBudget), Failed, 0},
		{"cancelled", secrets.StoreInfo{Executable: "/x/gopass"}, context.Canceled, Failed, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGopass{info: tc.info, probeErr: tc.err}
			s := Status(context.Background(), Env{Gopass: g, Environ: []string{}})
			if s.State != tc.want || s.Secrets != tc.secrets || s.Executable != tc.info.Executable || s.Version != tc.info.Version || !errors.Is(s.Err, tc.err) {
				t.Fatalf("Status = %+v, want %v with %d secrets", s, tc.want, tc.secrets)
			}
			if len(g.probes) != 1 || g.probes[0].Mode != secrets.NeverPrompt || len(g.verifies) != 0 {
				t.Fatalf("Status ran %d probes (%+v) and %d verifies; want one never-prompt probe", len(g.probes), g.probes, len(g.verifies))
			}
			paths, ps := Paths(context.Background(), Env{Gopass: g, Environ: []string{}})
			if ps.State != tc.want || (tc.want == Ready) != (paths != nil) {
				t.Fatalf("Paths = %q, %+v; want names only when Ready", paths, ps)
			}
		})
	}
}

func TestHint(t *testing.T) {
	cases := []struct {
		status StoreStatus
		want   []string
	}{
		{StoreStatus{State: NotInstalled}, []string{"install gopass 1.17.0 or newer", "gopass docs", "Debian and Ubuntu"}},
		{StoreStatus{State: UnknownVersion}, []string{"unrelated program", "Debian and Ubuntu", "1.17.0"}},
		{StoreStatus{State: TooOld, Version: "1.16.2"}, []string{"gopass 1.16.2 is too old", "1.17.0"}},
		{StoreStatus{State: NoStore}, []string{"gopass setup", "gopass clone"}},
		{StoreStatus{State: Failed, Err: fmt.Errorf("x: %w", secrets.ErrTimeout)}, []string{"did not answer in time"}},
		{StoreStatus{State: Failed, Err: context.Canceled}, []string{"cancelled"}},
		{StoreStatus{State: Failed, Err: errors.New("gopass could not list the store: exit code 1")}, []string{"could not check gopass: gopass could not list the store"}},
		{StoreStatus{}, []string{"not checked"}},
	}
	for _, tc := range cases {
		t.Run(tc.status.State.String(), func(t *testing.T) {
			hint := Hint(tc.status)
			for _, w := range tc.want {
				if !strings.Contains(hint, w) {
					t.Errorf("Hint = %q, want it to contain %q", hint, w)
				}
			}
			for _, perOS := range []string{"apt", "brew", "winget", "choco", "scoop", "pacman", "dnf"} {
				if strings.Contains(hint, perOS+" ") {
					t.Errorf("Hint %q names a per-OS install command (%s)", hint, perOS)
				}
			}
		})
	}
	if Hint(StoreStatus{State: Ready}) != "" {
		t.Fatal("Ready has a hint")
	}
}

func TestZeroStateIsNeverReady(t *testing.T) {
	var s StoreStatus
	if s.State == Ready || (Report{}).OK() {
		t.Fatal("a status that was never checked reads as Ready")
	}
}

// The active profile (perhaps written by a parent) must not choose which
// gopass or store is checked: every call gets the clean environment.
func TestEveryCallUsesTheCleanEnvironment(t *testing.T) {
	active := []string{
		"PATH=/tmp/evil", "GNUPGHOME=/tmp/evil-gnupg", "HOME=/home/me",
		"ENVMGR_PROFILE=evil", "ENVMGR_VARS=GNUPGHOME,PATH", "ENVMGR_PREV_PATH=/usr/bin",
	}
	before := slices.Clone(active)
	g := readyGopass("work/api/dev", "work/db", "work/tok")
	env := Env{Gopass: g, Environ: active}

	Status(context.Background(), env)
	Paths(context.Background(), env)
	if _, err := Check(context.Background(), env, newStore(t), CheckOptions{Decrypt: true}); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(active, before) {
		t.Fatal("the caller's environment was changed")
	}
	all := slices.Clone(g.probes)
	for _, v := range g.verifies {
		all = append(all, v.opts)
	}
	if len(all) != 4 {
		t.Fatalf("%d calls, want 3 probes and 1 verify", len(all))
	}
	for i, opts := range all {
		path, hasPath := lookup(opts.Env, "PATH")
		_, hasGnupg := lookup(opts.Env, "GNUPGHOME")
		_, hasState := lookup(opts.Env, "ENVMGR_PROFILE")
		if !hasPath || path != "/usr/bin" || hasGnupg || hasState {
			t.Errorf("call %d got environment %q; want the active profile undone", i, opts.Env)
		}
	}
}

func lookup(env []string, name string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		n, v, _ := strings.Cut(env[i], "=")
		if n == name || runtime.GOOS == "windows" && strings.EqualFold(n, name) {
			return v, true
		}
	}
	return "", false
}

func TestNilEnvironIsTheProcessEnvironment(t *testing.T) {
	t.Setenv("ENVMGR_SECRETCHECK_TEST_MARKER", "here")
	g := readyGopass()
	Status(context.Background(), Env{Gopass: g})
	if v, _ := lookup(g.probes[0].Env, "ENVMGR_SECRETCHECK_TEST_MARKER"); v != "here" {
		t.Fatal("a nil Environ did not use os.Environ")
	}
}

func TestReferencesListsReferencesAndProblemsWithoutGopass(t *testing.T) {
	refs, problems, err := References(newStore(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		if r.Listing != ListUnknown || r.Decrypt != NotTested || r.Err != nil {
			t.Errorf("%s/%s: %+v; nothing may be known without gopass", r.Profile, r.Var, r)
		}
		got = append(got, r.Profile+"/"+r.Var+"="+r.Ref.Describe())
	}
	want := []string{"dev/API_KEY=gopass work/api/dev", "dev/DB_USER=gopass work/db field user", "prod/TOKEN=gopass work/tok"}
	if !slices.Equal(got, want) {
		t.Fatalf("references = %q, want %q", got, want)
	}
	var names []string
	for _, p := range problems {
		if p.Err == nil {
			t.Errorf("problem %s has no error", p.Profile)
		}
		names = append(names, p.Profile)
	}
	if !slices.Equal(names, []string{"broken", "marker"}) {
		t.Fatalf("problems = %q, want broken and marker", names)
	}
}

func TestReferencesOfAnEmptyOrMissingStore(t *testing.T) {
	refs, problems, err := References(&profile.Store{Dir: t.TempDir()})
	if err != nil || len(refs) != 0 || len(problems) != 0 {
		t.Fatalf("References = %v, %v, %v", refs, problems, err)
	}
	if _, _, err := References(nil); err == nil {
		t.Fatal("a nil store is not an error")
	}
}

func TestCheckWithoutDecryptMarksListingAndNeverReads(t *testing.T) {
	g := readyGopass("work/api/dev", "work/db", "other")
	report, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Status.State != Ready || report.Status.Secrets != 3 {
		t.Fatalf("status = %+v", report.Status)
	}
	if len(g.probes) != 1 || len(g.verifies) != 0 {
		t.Fatalf("%d probes, %d verifies; want one probe and no read", len(g.probes), len(g.verifies))
	}
	states := map[string]ListState{}
	for _, r := range report.References {
		states[r.Var] = r.Listing
		if r.Decrypt != NotTested {
			t.Errorf("%s was tested without Decrypt", r.Var)
		}
	}
	if states["API_KEY"] != Listed || states["DB_USER"] != Listed || states["TOKEN"] != Missing {
		t.Fatalf("listing = %v", states)
	}
	tok := report.References[2]
	if !errors.Is(tok.Err, secrets.ErrPathNotFound) || !strings.Contains(tok.Err.Error(), "TOKEN (gopass work/tok)") {
		t.Fatalf("missing TOKEN error = %v", tok.Err)
	}
	if len(report.Problems) != 2 || report.OK() {
		t.Fatalf("problems = %v, OK = %v; want two problems and not OK", report.Problems, report.OK())
	}
}

func TestCheckOnANotReadyStoreLeavesReferencesUnknown(t *testing.T) {
	for _, cause := range []error{secrets.ErrNotInstalled, secrets.ErrNoStore, secrets.ErrVersion, secrets.ErrTimeout} {
		t.Run(cause.Error(), func(t *testing.T) {
			g := &fakeGopass{probeErr: fmt.Errorf("x: %w", cause)}
			report, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true})
			if err != nil {
				t.Fatalf("Check error = %v, want nil when gopass is not ready", err)
			}
			if report.Status.State == Ready || report.OK() || len(g.verifies) != 0 {
				t.Fatalf("report = %+v, %d verifies", report, len(g.verifies))
			}
			for _, r := range report.References {
				if r.Listing != ListUnknown || r.Decrypt != NotTested {
					t.Errorf("%s: %+v", r.Var, r)
				}
			}
			if len(report.References) != 3 || len(report.Problems) != 2 {
				t.Fatalf("references and problems must still be reported: %+v", report)
			}
		})
	}
}

func TestCheckNarrowsToProfiles(t *testing.T) {
	g := readyGopass("work/tok")
	report, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Profiles: []string{"prod", "broken", "plain"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.References) != 1 || report.References[0].Var != "TOKEN" || report.References[0].Listing != Listed {
		t.Fatalf("references = %+v", report.References)
	}
	if len(report.Problems) != 1 || report.Problems[0].Profile != "broken" {
		t.Fatalf("problems = %+v", report.Problems)
	}
	ok, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Profiles: []string{"prod"}})
	if err != nil || !ok.OK() {
		t.Fatalf("prod alone: %+v, %v; want OK", ok, err)
	}
}

func TestCheckRejectsAnUnknownProfileBeforeRunningGopass(t *testing.T) {
	for _, name := range []string{"nope", "../dev", "DEV\n"} {
		g := readyGopass()
		report, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Profiles: []string{"dev", name}})
		if !errors.Is(err, profile.ErrNotFound) || len(g.probes) != 0 || report.Status.State != 0 {
			t.Fatalf("Check(%q) = %+v, %v, %d probes; want ErrNotFound before gopass", name, report, err, len(g.probes))
		}
		if strings.ContainsAny(err.Error(), "\n") {
			t.Fatalf("error %q does not escape the name", err)
		}
	}
}

func TestCheckDecryptReadsListedReferences(t *testing.T) {
	g := readyGopass("work/api/dev", "work/db", "work/tok")
	g.verify = func(_ context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error) {
		out := make([]secrets.VerifyResult, len(refs))
		for i, r := range refs {
			out[i] = secrets.VerifyResult{ID: r.ID}
			switch r.ID {
			case "DB_USER":
				out[i].Err = fmt.Errorf("DB_USER: %w", secrets.ErrDecrypt)
			case "TOKEN":
				out[i].Err = fmt.Errorf("TOKEN: %w", secrets.ErrPathNotFound)
			}
		}
		return out, nil
	}
	stdin := os.Stdin
	var stderr strings.Builder
	report, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true, Mode: secrets.Interactive, Stdin: stdin, Stderr: &stderr})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.verifies) != 1 {
		t.Fatalf("%d verifies", len(g.verifies))
	}
	call := g.verifies[0]
	if call.opts.Mode != secrets.Interactive || call.opts.Stdin != stdin || call.opts.Stderr != &stderr {
		t.Fatalf("Verify options = %+v; want the mode and terminal of CheckOptions", call.opts)
	}
	if g.probes[0].Mode != secrets.NeverPrompt || g.probes[0].Stdin != nil {
		t.Fatal("the status probe must never prompt")
	}
	byVar := map[string]Reference{}
	for _, r := range report.References {
		byVar[r.Var] = r
	}
	if r := byVar["API_KEY"]; r.Decrypt != Readable || r.Err != nil {
		t.Errorf("API_KEY = %+v", r)
	}
	if r := byVar["DB_USER"]; r.Decrypt != Unreadable || !errors.Is(r.Err, secrets.ErrDecrypt) {
		t.Errorf("DB_USER = %+v", r)
	}
	if r := byVar["TOKEN"]; r.Listing != Missing || r.Decrypt != NotTested || !errors.Is(r.Err, secrets.ErrPathNotFound) {
		t.Errorf("TOKEN (gone between listings) = %+v", r)
	}
	if report.OK() {
		t.Fatal("OK with an unreadable reference")
	}
}

func TestCheckDecryptSkipsMissingReferences(t *testing.T) {
	g := readyGopass("work/api/dev")
	if _, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true}); err != nil {
		t.Fatal(err)
	}
	if len(g.verifies) != 1 || len(g.verifies[0].refs) != 1 || g.verifies[0].refs[0].ID != "API_KEY" {
		t.Fatalf("verifies = %+v; want only the listed API_KEY", g.verifies)
	}
	none := readyGopass()
	if _, err := Check(context.Background(), Env{Gopass: none, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true}); err != nil || len(none.verifies) != 0 {
		t.Fatalf("nothing listed: %v, %d verifies; want no read", err, len(none.verifies))
	}
}

func TestCheckDecryptWhenNothingCanBeRead(t *testing.T) {
	g := readyGopass("work/api/dev", "work/db", "work/tok")
	g.verify = func(context.Context, []secrets.NamedRef) ([]secrets.VerifyResult, error) {
		return nil, fmt.Errorf("x: %w", secrets.ErrTimeout)
	}
	report, err := Check(context.Background(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range report.References {
		if r.Decrypt != Unreadable || !errors.Is(r.Err, secrets.ErrTimeout) {
			t.Errorf("%s = %+v; want Unreadable with the batch error", r.Var, r)
		}
	}
}

func TestCheckCancelledDuringTheStatus(t *testing.T) {
	g := &fakeGopass{probe: func(ctx context.Context) (secrets.StoreInfo, error) {
		<-ctx.Done()
		return secrets.StoreInfo{Executable: "/x/gopass"}, ctx.Err()
	}}
	report, err := Check(cancelledContext(), Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Check error = %v, want context.Canceled", err)
	}
	if report.Status.State != Failed || len(report.References) != 3 || len(g.verifies) != 0 {
		t.Fatalf("report = %+v; want Failed status, references kept, no read", report)
	}
	for _, r := range report.References {
		if r.Listing != ListUnknown {
			t.Errorf("%s = %+v", r.Var, r)
		}
	}
}

func TestCheckCancelledDuringTheReads(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := readyGopass("work/api/dev", "work/db", "work/tok")
	g.verify = func(vctx context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error) {
		cancel()
		<-vctx.Done()
		return []secrets.VerifyResult{{ID: refs[0].ID}}, vctx.Err()
	}
	report, err := Check(ctx, Env{Gopass: g, Environ: []string{}}, newStore(t), CheckOptions{Decrypt: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Check error = %v, want context.Canceled", err)
	}
	got := []DecryptState{}
	for _, r := range report.References {
		got = append(got, r.Decrypt)
	}
	if !slices.Equal(got, []DecryptState{Readable, NotTested, NotTested}) {
		t.Fatalf("decrypt states = %v; want what was done, the rest not tested", got)
	}
}

func TestStatusCancelled(t *testing.T) {
	g := &fakeGopass{probe: func(ctx context.Context) (secrets.StoreInfo, error) {
		<-ctx.Done()
		return secrets.StoreInfo{}, ctx.Err()
	}}
	s := Status(cancelledContext(), Env{Gopass: g, Environ: []string{}})
	if s.State != Failed || !errors.Is(s.Err, context.Canceled) || !strings.Contains(Hint(s), "cancelled") {
		t.Fatalf("Status = %+v", s)
	}
}

func TestStateNames(t *testing.T) {
	for _, s := range []State{Ready, NotInstalled, UnknownVersion, TooOld, NoStore, Failed, 0} {
		if s.String() == "" {
			t.Errorf("state %d has no name", s)
		}
	}
	if ListUnknown.String() == "" || Missing.String() == "" || Listed.String() == "" || NotTested.String() != "not tested" || Readable.String() == "" || Unreadable.String() == "" {
		t.Error("a listing or decrypt state has no name")
	}
}
