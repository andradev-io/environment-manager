package secrets

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

func TestProbeReportsVersionAndSecretNames(t *testing.T) {
	f := newFake(t, versionRule(goodVersion),
		fakeRule{Args: []string{"ls", "--flat"}, Stdout: "work/b\r\n\nwork/a\nwork/b\nwork/a/sub\n"})

	info, err := testGopass().Probe(context.Background(), Options{Env: f.env()})

	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if info.Executable != filepath.Join(fakeBinDir, "gopass"+exeSuffix()) || info.Version != "1.17.4" {
		t.Fatalf("Probe = %+v", info)
	}
	if want := []string{"work/b", "work/a", "work/a/sub"}; !slices.Equal(info.Paths, want) {
		t.Fatalf("Paths = %q, want %q (listing order, no empty lines or repeats)", info.Paths, want)
	}
	if got := argsOf(f.calls()); !slices.EqualFunc(got, [][]string{{"--version"}, {"ls", "--flat"}}, slices.Equal) {
		t.Fatalf("calls = %q; Probe must never run show", got)
	}
}

func TestProbeOnAnEmptyStoreHasNonNilPaths(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), fakeRule{Args: []string{"ls", "--flat"}})
	info, err := testGopass().Probe(context.Background(), Options{Env: f.env()})
	if err != nil || info.Paths == nil || len(info.Paths) != 0 {
		t.Fatalf("Probe = %+v, %v; want an empty, non-nil Paths", info, err)
	}
}

func TestProbeStates(t *testing.T) {
	exe := filepath.Join(fakeBinDir, "gopass"+exeSuffix())
	cases := []struct {
		name        string
		rules       []fakeRule
		want        error
		wantExe     string
		wantVersion string
	}{
		{"too old", []fakeRule{versionRule("gopass 1.16.2 (x) go1.22\n")}, ErrVersion, exe, "1.16.2"},
		{"unparseable version", []fakeRule{versionRule("gopass - a GTK password manager\n")}, ErrVersion, exe, ""},
		{"version exits non-zero", []fakeRule{{Args: []string{"--version"}, Exit: 2}}, ErrVersion, exe, ""},
		{"no store", []fakeRule{versionRule(goodVersion), {Args: []string{"ls", "--flat"}, Exit: 6, Stderr: "no store"}}, ErrNoStore, exe, "1.17.4"},
		{"listing failed", []fakeRule{versionRule(goodVersion), {Args: []string{"ls", "--flat"}, Exit: 1, Stderr: "broken"}}, ErrReadFailed, exe, "1.17.4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, tc.rules...)
			info, err := testGopass().Probe(context.Background(), Options{Env: f.env()})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Probe error = %v, want %v", err, tc.want)
			}
			if info.Executable != tc.wantExe || info.Version != tc.wantVersion || info.Paths != nil {
				t.Fatalf("Probe info = %+v, want executable %q, version %q, no paths", info, tc.wantExe, tc.wantVersion)
			}
		})
	}
}

func TestProbeWithoutGopass(t *testing.T) {
	info, err := testGopass().Probe(context.Background(), Options{Env: []string{"PATH=" + t.TempDir()}})
	if !errors.Is(err, ErrNotInstalled) || info.Executable != "" || info.Version != "" || info.Paths != nil {
		t.Fatalf("Probe = %+v, %v; want ErrNotInstalled and nothing learned", info, err)
	}
}

func TestProbeTimeout(t *testing.T) {
	f := newFake(t, fakeRule{Args: []string{"--version"}, Stdout: goodVersion, SleepMS: 30000})
	g := testGopass()
	g.neverPromptCommandLimit = 500 * time.Millisecond
	start := time.Now()
	_, err := g.Probe(context.Background(), Options{Env: f.env()})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Probe = %v; want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Probe took %s", elapsed)
	}
}

func TestVerifyReadsEachReferenceOnItsOwn(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "b", "c"),
		passwordRule("a", "VALUE-A"),
		fakeRule{Args: fieldArgs("a", "user"), Exit: 1, Stderr: "Error: key not found in entry VALUE-A\n"},
		fakeRule{Args: passwordArgs("b"), Exit: 1, Stderr: "Error: decryption failed: VALUE-B-LEAK\n"},
		fieldRule("c", "f", "VALUE-C"),
	)
	refs := []NamedRef{
		{ID: "A", Ref: passwordRef("a")},
		{ID: "MISSING", Ref: passwordRef("nope")},
		{ID: "A2", Ref: passwordRef("a")},
		{ID: "NOFIELD", Ref: fieldRef("a", "user")},
		{ID: "INVALID", Ref: profile.SecretRef{Provider: "vault", Path: "a"}},
		{ID: "LOCKED", Ref: passwordRef("b")},
		{ID: "LOCKED2", Ref: passwordRef("b")},
		{ID: "FIELD", Ref: fieldRef("c", "f")},
	}

	results, err := testGopass().Verify(context.Background(), refs, Options{Env: f.env()})

	if err != nil || len(results) != len(refs) {
		t.Fatalf("Verify = %v, %v", results, err)
	}
	want := map[string]error{"MISSING": ErrPathNotFound, "NOFIELD": ErrFieldNotFound, "INVALID": ErrInvalidReference, "LOCKED": ErrDecrypt, "LOCKED2": ErrDecrypt}
	for i, r := range results {
		if r.ID != refs[i].ID {
			t.Fatalf("result %d is %q, want %q (order of refs)", i, r.ID, refs[i].ID)
		}
		if w := want[r.ID]; (w == nil) != (r.Err == nil) || w != nil && !errors.Is(r.Err, w) {
			t.Errorf("%s: %v, want %v", r.ID, r.Err, w)
		}
		if r.Err == nil {
			continue
		}
		assertNoValue(t, r.Err, "VALUE-A", "VALUE-B-LEAK", "VALUE-C")
		var refErr *RefError
		if !errors.As(r.Err, &refErr) || refErr.Var != r.ID || !strings.HasPrefix(r.Err.Error(), r.ID+" (") {
			t.Errorf("%s: error %q does not name its own ID", r.ID, r.Err)
		}
	}
	if !PromptMayHelp(results[5].Err) || !PromptMayHelp(results[6].Err) {
		t.Error("a locked reference must say a prompt may help, also when its result is shared")
	}
	wantCalls := [][]string{{"--version"}, {"ls", "--flat"}, passwordArgs("a"), fieldArgs("a", "user"), passwordArgs("b"), fieldArgs("c", "f")}
	if got := argsOf(f.calls()); !slices.EqualFunc(got, wantCalls, slices.Equal) {
		t.Fatalf("calls = %q, want %q (one version check and listing, each path and field once, none for missing or invalid)", got, wantCalls)
	}
}

func TestVerifyWithNoReferencesRunsNothing(t *testing.T) {
	f := newFake(t)
	results, err := testGopass().Verify(context.Background(), nil, Options{Env: f.env()})
	if err != nil || results == nil || len(results) != 0 || len(f.calls()) != 0 {
		t.Fatalf("Verify = %v, %v, %d calls", results, err, len(f.calls()))
	}
}

func TestVerifyFailsAsAWholeWhenNothingCanBeRead(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), fakeRule{Args: []string{"ls", "--flat"}, Exit: 6})
	results, err := testGopass().Verify(context.Background(), []NamedRef{{ID: "A", Ref: passwordRef("a")}}, Options{Env: f.env()})
	if results != nil || !errors.Is(err, ErrNoStore) {
		t.Fatalf("Verify = %v, %v; want ErrNoStore and no results", results, err)
	}
}

func TestVerifyBudgetFailsTheRestWithoutReading(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "b"),
		fakeRule{Args: passwordArgs("a"), Stdout: "va", SleepMS: 5000},
		passwordRule("b", "vb"),
	)
	g := testGopass()
	refs := []NamedRef{{ID: "A", Ref: passwordRef("a")}, {ID: "B", Ref: passwordRef("b")}}

	start := time.Now()
	results, err := g.Verify(context.Background(), refs, Options{Env: f.env(), BatchLimit: time.Second})
	elapsed := time.Since(start)

	if err != nil || len(results) != 2 {
		t.Fatalf("Verify = %v, %v", results, err)
	}
	for _, r := range results {
		if !errors.Is(r.Err, ErrBatchBudget) {
			t.Errorf("%s: %v, want ErrBatchBudget", r.ID, r.Err)
		}
	}
	if elapsed > 4*time.Second {
		t.Fatalf("Verify took %s with a 1s budget", elapsed)
	}
	for _, c := range f.calls() {
		if slices.Equal(c.Args, passwordArgs("b")) {
			t.Fatal("b was read after the budget ran out")
		}
	}
}

func TestVerifyCancelLeavesTheRestUntested(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "b", "c"),
		passwordRule("a", "va"),
		fakeRule{Args: passwordArgs("b"), Stdout: "vb", SleepMS: 30000},
		passwordRule("c", "vc"),
	)
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(700*time.Millisecond, cancel)
	defer timer.Stop()
	refs := []NamedRef{{ID: "A", Ref: passwordRef("a")}, {ID: "B", Ref: passwordRef("b")}, {ID: "C", Ref: passwordRef("c")}}

	start := time.Now()
	results, err := testGopass().Verify(ctx, refs, Options{Env: f.env()})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Verify error = %v, want context.Canceled", err)
	}
	if len(results) != 1 || results[0].ID != "A" || results[0].Err != nil {
		t.Fatalf("results = %v; want only A, readable (B was interrupted, C never reached)", results)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Verify took %s after cancel", elapsed)
	}
}

func TestBatchLimitLowersTheNeverPromptBudget(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{Args: passwordArgs("a"), Stdout: "va", SleepMS: 5000})
	start := time.Now()
	values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env(), BatchLimit: time.Second})
	elapsed := time.Since(start)
	if values != nil || !errors.Is(err, ErrBatchBudget) || !PromptMayHelp(err) || !strings.Contains(err.Error(), "1s") {
		t.Fatalf("Read = %v, %v; want ErrBatchBudget naming 1s", values, err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("Read took %s with a 1s budget", elapsed)
	}
}

func TestBatchLimitCanOnlyLowerTheBudget(t *testing.T) {
	g := testGopass()
	cases := []struct {
		name  string
		limit time.Duration
		want  time.Duration
	}{
		{"zero keeps", 0, g.neverPromptBatchLimit},
		{"negative keeps", -time.Second, g.neverPromptBatchLimit},
		{"higher keeps", time.Hour, g.neverPromptBatchLimit},
		{"lower lowers", 3 * time.Second, 3 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := g.newBatch(context.Background(), Options{BatchLimit: tc.limit}, "gopass", nil)
			defer b.finish()
			if b.batchLimit != tc.want || b.callerDeadlineIsBudget {
				t.Fatalf("batch limit = %s (caller deadline %v), want %s", b.batchLimit, b.callerDeadlineIsBudget, tc.want)
			}
		})
	}
	t.Run("interactive ignores it", func(t *testing.T) {
		b := g.newBatch(context.Background(), Options{Mode: Interactive, BatchLimit: time.Second}, "gopass", nil)
		defer b.finish()
		if _, has := b.ctx.Deadline(); has || b.batchLimit != 0 {
			t.Fatalf("interactive batch has a budget: %s", b.batchLimit)
		}
	})
}

func TestCallerDeadlineIsTheBudgetOnlyWithBatchLimit(t *testing.T) {
	cases := []struct {
		name  string
		limit time.Duration
		want  error
	}{
		{"with BatchLimit", 10 * time.Second, ErrBatchBudget},
		{"without BatchLimit", 0, context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{Args: passwordArgs("a"), Stdout: "va", SleepMS: 5000})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			start := time.Now()
			_, err := testGopass().Read(ctx, map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env(), BatchLimit: tc.limit})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Read = %v, want %v", err, tc.want)
			}
			if tc.want == ErrBatchBudget && (!PromptMayHelp(err) || !strings.Contains(err.Error(), "1s for all references")) {
				t.Fatalf("%v: running out of the budget is fixable in a terminal, and the message gives the rounded budget", err)
			}
			if elapsed := time.Since(start); elapsed > 4*time.Second {
				t.Fatalf("Read took %s", elapsed)
			}
		})
	}
}

func TestOptionsWaitDelayOverridesTheDefault(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "holder.pid")
	f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{
		Args: passwordArgs("a"), Stdout: "HELD-VALUE",
		Grandchild: "hold-pipes", GrandchildSeconds: 30, PIDFile: pidFile,
	})
	g := testGopass()
	g.waitDelay = 20 * time.Second

	start := time.Now()
	_, err := g.Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env(), WaitDelay: 300 * time.Millisecond})
	elapsed := time.Since(start)

	if !errors.Is(err, ErrReadFailed) || !strings.Contains(err.Error(), "kept its output open") {
		t.Fatalf("Read = %v; want ErrReadFailed", err)
	}
	if elapsed > 8*time.Second {
		t.Fatalf("Read took %s; Options.WaitDelay was not used", elapsed)
	}
	holder := waitForPID(t, pidFile)
	killProcess(holder)
	waitUntilGone(t, holder, 10*time.Second)
}

// A reference typed in the TUI, or passed by any caller, may hold terminal
// escapes or invisible characters: errors show them escaped, never raw.
func TestErrorsEscapeHostileNamesAndPaths(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"))
	refs := []NamedRef{
		{ID: "A\x1b[2J", Ref: passwordRef("a\x1b[31mx")},
		{ID: "B", Ref: fieldRef("a", "f\x07")},
		{ID: "C\u202e", Ref: passwordRef("gone\u202ex\u2028y")},
	}
	results, err := testGopass().Verify(context.Background(), refs, Options{Env: f.env()})
	if err != nil || len(results) != 3 {
		t.Fatalf("Verify = %v, %v", results, err)
	}
	assertEscaped := func(t *testing.T, msg string) {
		t.Helper()
		if strings.ContainsAny(msg, "\x1b\x07\u202e\u2028") {
			t.Fatalf("error %q holds raw control or invisible characters", msg)
		}
	}
	for _, r := range results {
		if r.Err == nil {
			t.Fatalf("%q was readable", r.ID)
		}
		assertEscaped(t, r.Err.Error())
	}
	if msg := results[0].Err.Error(); !strings.Contains(msg, `A\x1b[2J (gopass a\x1b[31mx)`) {
		t.Fatalf("error %q does not show the escaped name and path", msg)
	}
	if msg := results[2].Err.Error(); !strings.Contains(msg, `C\u202e (gopass gone\u202ex\u2028y)`) {
		t.Fatalf("error %q does not show the escaped name and path", msg)
	}

	_, readErr := testGopass().Read(context.Background(), map[string]profile.SecretRef{
		"X": passwordRef("gone\u202e1"), "Y": passwordRef("gone\u20282"),
	}, Options{Env: f.env()})
	if !errors.Is(readErr, ErrPathNotFound) {
		t.Fatalf("Read = %v", readErr)
	}
	assertEscaped(t, readErr.Error())
	var batchErr *Error
	if !errors.As(readErr, &batchErr) {
		t.Fatalf("Read = %T", readErr)
	}
	assertEscaped(t, batchErr.Detail)
	for _, r := range batchErr.Refs {
		assertEscaped(t, r.Error())
	}
	// A RefError built without a message escapes too.
	assertEscaped(t, (&RefError{Var: "V\x1b", Ref: passwordRef("p\x1b"), Cause: ErrReadFailed}).Error())
}
