package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

const (
	tuiAPISecret = "tui-api-s3cr3t"
	tuiDBSecret  = "tui-db-s3cr3t"
)

// tuiProvider answers from values or fails with err, and records its calls.
type tuiProvider struct {
	err   error
	calls int
	mode  secrets.Mode
}

func (p *tuiProvider) Name() string { return profile.ProviderGopass }

func (p *tuiProvider) Read(_ context.Context, refs map[string]profile.SecretRef, opts secrets.Options) (map[string]string, error) {
	p.calls++
	p.mode = opts.Mode
	if p.err != nil {
		return nil, p.err
	}
	values := map[string]string{"work/api": tuiAPISecret, "work/db": tuiDBSecret}
	out := map[string]string{}
	for name, ref := range refs {
		out[name] = values[ref.Path]
	}
	return out, nil
}

var (
	tuiAPIRef = profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}
	tuiDBRef  = profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/db", Field: "username"}
)

// newSecretsHarness: "dev" has API_KEY and DB_USER (references) and URL
// (literal); "refs" has only a reference.
func newSecretsHarness(t *testing.T, kind shell.Kind, stdoutTTY bool, provider secrets.Provider) *harness {
	t.Helper()
	store := &profile.Store{Dir: t.TempDir()}
	dev := profile.Profile{Name: "dev", Vars: map[string]string{"URL": "http://dev"}, Secrets: map[string]profile.SecretRef{"API_KEY": tuiAPIRef, "DB_USER": tuiDBRef}}
	refs := profile.Profile{Name: "refs", Vars: map[string]string{}, Secrets: map[string]profile.SecretRef{"ONLY": tuiAPIRef}}
	for _, p := range []profile.Profile{dev, refs} {
		if err := store.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	h := &harness{t: t, store: store}
	h.app = New(Options{
		Checker:          missingChecker(),
		Store:            store,
		Shell:            kind,
		Lookup:           shell.MapLookup(map[string]string{}),
		StdoutIsTerminal: stdoutTTY,
		Secrets:          provider,
		Copy: func(s string) error {
			h.copied = append(h.copied, s)
			return nil
		},
	})
	h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return h
}

func assertNoSecretShown(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(s, tuiAPISecret) || strings.Contains(s, tuiDBSecret) {
			t.Fatalf("secret value rendered:\n%s", s)
		}
	}
}

func TestReferencesShownAsReferences(t *testing.T) {
	h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
	for _, keys := range [][]string{nil, {"r"}} {
		h.keys(keys...)
		v := h.view()
		for _, want := range []string{"API_KEY", "-> gopass work/api", "-> gopass work/db field username", "dev (3 variables)"} {
			if !strings.Contains(v, want) {
				t.Fatalf("reveal=%v: %q missing:\n%s", h.screen().reveal, want, v)
			}
		}
		assertNoSecretShown(t, v)
	}
	if got := h.screen().keys; strings.Join(got, ",") != "API_KEY,DB_USER,URL" {
		t.Fatalf("keys %v", got)
	}
	h.keys("down")
	if v := h.view(); strings.Contains(v, "no variables") || !strings.Contains(v, "refs (1 variables)") || !strings.Contains(v, "ONLY") {
		t.Fatalf("references-only profile:\n%s", v)
	}
}

// Phase 2 changed this: e on a reference opens the reference form, prefilled
// (it was refused in phase 1).
func TestEditingAReferenceOpensTheForm(t *testing.T) {
	h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
	h.keys("l", "e") // API_KEY is first
	s := h.screen()
	if s.mode != modeRefForm || s.refVar.Value() != "API_KEY" || s.refPath.Value() != "work/api" || s.refField.Value() != "" {
		t.Fatalf("mode %v var %q path %q field %q", s.mode, s.refVar.Value(), s.refPath.Value(), s.refField.Value())
	}
	h.keys("esc")
	h.keys("j", "e") // DB_USER: field username
	if s.mode != modeRefForm || s.refPath.Value() != "work/db" || s.refField.Value() != "username" {
		t.Fatalf("mode %v path %q field %q", s.mode, s.refPath.Value(), s.refField.Value())
	}
}

func TestALiteralNeverSilentlyReplacesAReference(t *testing.T) {
	h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
	h.keys("e") // list pane focused: new variable
	h.typeText("api_key")
	h.keys("enter")
	h.typeText("literal")
	h.keys("enter")
	msg, isErr := h.status()
	if !isErr || !strings.Contains(msg, "API_KEY is a reference") {
		t.Fatalf("status %q err=%v", msg, isErr)
	}
	p, err := h.store.Get("dev")
	if err != nil || p.Secrets["API_KEY"] != tuiAPIRef || len(p.Vars) != 1 {
		t.Fatalf("profile changed: %+v %v", p, err)
	}
}

func TestDeletingAReference(t *testing.T) {
	h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
	h.keys("l", "x")
	if msg, _ := h.status(); !strings.Contains(msg, `removed the reference API_KEY from profile "dev"`) {
		t.Fatalf("status %q", msg)
	}
	p, _ := h.store.Get("dev")
	if _, ok := p.Secrets["API_KEY"]; ok || p.Secrets["DB_USER"] != tuiDBRef {
		t.Fatalf("secrets %+v", p.Secrets)
	}
}

func TestActivationReadsSecretsWithoutPrompting(t *testing.T) {
	provider := &tuiProvider{mode: secrets.Interactive}
	h := newSecretsHarness(t, shell.Bash, false, provider)
	h.keys("enter")
	res := h.app.Result()
	if !h.quit || !strings.Contains(res.Code, "export API_KEY='"+tuiAPISecret+"'") {
		t.Fatalf("quit=%v result %+v", h.quit, res)
	}
	if provider.mode != secrets.NeverPrompt {
		t.Fatalf("TUI prompted (mode %v)", provider.mode)
	}
	if res.Message != `envmgr: activated profile "dev" (3 variables)` {
		t.Fatalf("message %q", res.Message)
	}
}

func TestActivationFailureShowsTheUseCommand(t *testing.T) {
	fake := buildFakeGopass(t)
	fake.Use(t, resolvetest.Version(), resolvetest.List("work/api", "work/db"), resolvetest.Locked("work/api"), resolvetest.Locked("work/db"))
	for _, sz := range [][2]int{{120, 30}, {80, 24}, {60, 15}, {40, 10}, {24, 6}} {
		h := newSecretsHarness(t, shell.PowerShell, false, secrets.NewGopass())
		h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		h.keys("enter")
		if h.quit || h.app.Result().Code != "" {
			t.Fatalf("%v: exited after a failed read", sz)
		}
		v := h.view()
		checkFits(t, v, sz[0], sz[1], "secrets error")
		assertNoSecretShown(t, v)
		if sz[0] < 80 {
			continue
		}
		if !strings.Contains(v, "Cannot activate dev") || !strings.Contains(v, "API_KEY (gopass work/api)") {
			t.Fatalf("%v: notice:\n%s", sz, v)
		}
		h.keys("c")
		want := "envmgr use dev --shell powershell | Invoke-Expression"
		if len(h.copied) != 1 || h.copied[0] != want {
			t.Fatalf("copied %v", h.copied)
		}
	}
}

func TestActivationFailureThatNoPromptFixesDoesNotOfferUse(t *testing.T) {
	fake := buildFakeGopass(t)
	fake.Use(t, resolvetest.Version(), resolvetest.List())
	h := newSecretsHarness(t, shell.Bash, false, secrets.NewGopass())
	h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.keys("enter")
	v := h.view()
	if h.quit || strings.Contains(v, "passphrase") || !strings.Contains(v, "Fix the cause above") {
		t.Fatalf("quit=%v notice:\n%s", h.quit, v)
	}
	h.keys("c")
	if len(h.copied) != 1 || h.copied[0] != "envmgr profile show dev" {
		t.Fatalf("copied %v", h.copied)
	}
}

func buildFakeGopass(t *testing.T) resolvetest.FakeGopass {
	t.Helper()
	fake, err := resolvetest.Build(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return fake
}

func TestCmdActivationRefusesReferences(t *testing.T) {
	provider := &tuiProvider{}
	h := newSecretsHarness(t, shell.Cmd, false, provider)
	h.keys("enter")
	v := h.view()
	if h.quit || provider.calls != 0 || !strings.Contains(v, "envmgr run dev -- <command>") || !strings.Contains(v, "on disk") {
		t.Fatalf("quit=%v calls=%d\n%s", h.quit, provider.calls, v)
	}
}

func TestActivationWithTerminalStdoutReadsNoSecret(t *testing.T) {
	provider := &tuiProvider{}
	h := newSecretsHarness(t, shell.Bash, true, provider)
	h.keys("enter")
	if provider.calls != 0 || !strings.Contains(h.view(), `eval "$(envmgr use dev --shell bash)"`) {
		t.Fatalf("calls=%d\n%s", provider.calls, h.view())
	}
}
