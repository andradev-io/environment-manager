package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Reference editing in the Profiles screen (phase 2, E2). "dev" has API_KEY
// (work/api), DB_USER (work/db field username) and the literal URL.

func refsHarness(t *testing.T, checker *fakeChecker) *harness {
	t.Helper()
	h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
	h.app.env.checker.Gopass = checker
	return h
}

func gopassRef(path, field string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}
}

// fillRef types the three fields of an open form (each after clearing it)
// and presses enter on each, which saves on the last one.
func (h *harness) fillRef(variable, path, field string) {
	h.t.Helper()
	for _, v := range []string{variable, path, field} {
		h.keys("ctrl+u")
		h.typeText(v)
		h.keys("enter")
	}
}

func (h *harness) secretsOf(name string) map[string]profile.SecretRef {
	h.t.Helper()
	p, err := h.store.Get(name)
	if err != nil {
		h.t.Fatalf("get %s: %v", name, err)
	}
	return p.Secrets
}

func TestNewReferenceWithAListedPath(t *testing.T) {
	c := readyChecker("work/api", "work/db", "work/new")
	h := refsHarness(t, c)
	h.keys("s") // list focused: empty form
	s := h.screen()
	if s.mode != modeRefForm || s.refVar.Value() != "" || s.refPath.Value() != "" {
		t.Fatalf("mode %v var %q path %q", s.mode, s.refVar.Value(), s.refPath.Value())
	}
	if v := h.view(); !strings.Contains(v, `Secret reference in "dev"`) || !strings.Contains(v, "envmgr only reads; create secrets with gopass") {
		t.Fatalf("form:\n%s", v)
	}
	h.fillRef("NEW_KEY", "work/new", "")
	if s.mode != modeNormal {
		t.Fatalf("mode %v status %q", s.mode, s.status)
	}
	if got := h.secretsOf("dev")["NEW_KEY"]; got != gopassRef("work/new", "") {
		t.Fatalf("saved %+v", got)
	}
	msg, isErr := h.status()
	if isErr || msg != `saved the reference NEW_KEY in profile "dev"` || s.selectedVar() != "NEW_KEY" {
		t.Fatalf("status %q err=%v var %q", msg, isErr, s.selectedVar())
	}
	if probes, verifies := c.counts(); probes != 1 || verifies != 0 {
		t.Fatalf("probes %d verifies %d", probes, verifies)
	}
	if c.probes[0].Mode != secrets.NeverPrompt {
		t.Fatalf("listing could prompt: %v", c.probes[0].Mode)
	}
}

func TestUnlistedPathAsksWithoutRepeatingIt(t *testing.T) {
	const pasted = "hunter2-the-actual-secret"
	h := refsHarness(t, readyChecker("work/api", "work/db"))
	h.keys("s")
	h.fillRef("PASTED", pasted, "")
	s := h.screen()
	if s.mode != modeRefConfirmUnlisted {
		t.Fatalf("mode %v status %q", s.mode, s.status)
	}
	q := strings.Join(s.ref.question, "\n")
	if q != "this path is not in gopass; save it anyway? (y/n)" || strings.Contains(s.status, pasted) {
		t.Fatalf("question %q status %q", q, s.status)
	}
	if !strings.Contains(h.view(), "save it anyway? (y/n)") {
		t.Fatalf("question not shown:\n%s", h.view())
	}
	h.keys("n")
	if _, ok := h.secretsOf("dev")["PASTED"]; ok || s.mode != modeRefForm {
		t.Fatalf("saved after n, mode %v", s.mode)
	}
	if strings.Contains(s.status, pasted) {
		t.Fatalf("status repeats the path: %q", s.status)
	}
	// Saving anyway.
	h.keys("enter", "enter", "enter", "y")
	if got := h.secretsOf("dev")["PASTED"]; got.Path != pasted || strings.Contains(s.status, pasted) {
		t.Fatalf("saved %+v status %q", got, s.status)
	}
}

func TestPathHints(t *testing.T) {
	cases := []struct {
		name, path string
		checker    *fakeChecker
		want       string
	}{
		{"folder", "work/team", readyChecker("work/team/a", "work/team/b"), "this path is a folder in gopass, not a secret"},
		{"backslash", `work\api`, readyChecker("work/api"), `gopass paths use "/" between folders, not "\"`},
		{"not checkable", "work/api", missingChecker(), "this path could not be checked: gopass was not found"},
		{"trailing space", "work/api ", readyChecker("work/api"), "this path is not in gopass"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := refsHarness(t, tc.checker)
			h.keys("s")
			h.fillRef("X", tc.path, "")
			s := h.screen()
			q := strings.Join(s.ref.question, " ")
			if s.mode != modeRefConfirmUnlisted || !strings.Contains(q, tc.want) || !strings.HasSuffix(q, "save it anyway? (y/n)") {
				t.Fatalf("mode %v question %q", s.mode, q)
			}
			if strings.Contains(q, tc.path) {
				t.Fatalf("question repeats the path: %q", q)
			}
		})
	}
}

func TestReplacingALiteralAsksAndNeverCopiesItsValue(t *testing.T) {
	h := refsHarness(t, readyChecker("work/api", "work/db", "work/url"))
	h.keys("l", "j", "j", "s") // URL, a literal
	s := h.screen()
	if s.selectedVar() != "URL" || s.mode != modeRefForm || s.refVar.Value() != "URL" || s.refPath.Value() != "" || s.refField.Value() != "" {
		t.Fatalf("var %q mode %v form %q %q %q", s.selectedVar(), s.mode, s.refVar.Value(), s.refPath.Value(), s.refField.Value())
	}
	if strings.Contains(h.view(), "http://dev") {
		t.Fatal("the literal's value is shown in the form")
	}
	h.keys("enter")
	h.typeText("work/url")
	h.keys("enter", "enter")
	want := "URL has a stored value; replace it with the reference? The value is deleted. (y/n)"
	if s.mode != modeRefConfirmReplace || strings.Join(s.ref.question, "") != want {
		t.Fatalf("mode %v question %q", s.mode, s.ref.question)
	}
	h.keys("n")
	if h.vars("dev")["URL"] != "http://dev" || s.mode != modeRefForm || s.status != "nothing was changed" {
		t.Fatalf("changed after n: %v mode %v status %q", h.vars("dev"), s.mode, s.status)
	}
	h.keys("enter", "enter", "enter", "y")
	if _, ok := h.vars("dev")["URL"]; ok || h.secretsOf("dev")["URL"] != gopassRef("work/url", "") {
		t.Fatalf("vars %v secrets %v", h.vars("dev"), h.secretsOf("dev"))
	}
	if msg, _ := h.status(); msg != `saved the reference URL in profile "dev"; its stored value was deleted` {
		t.Fatalf("status %q", msg)
	}
}

func TestReplacingALiteralDifferingOnlyByCase(t *testing.T) {
	h := refsHarness(t, readyChecker("work/url"))
	h.keys("s")
	h.fillRef("url", "work/url", "")
	s := h.screen()
	q := strings.Join(s.ref.question, "")
	if s.mode != modeRefConfirmReplace || !strings.HasPrefix(q, "URL has a stored value (names differing only by case are one variable); replace it with the reference url?") {
		t.Fatalf("mode %v question %q", s.mode, q)
	}
	h.keys("y")
	sec := h.secretsOf("dev")
	if _, ok := h.vars("dev")["URL"]; ok || sec["url"] != gopassRef("work/url", "") {
		t.Fatalf("vars %v secrets %v", h.vars("dev"), sec)
	}
	if msg, _ := h.status(); !strings.Contains(msg, "removed the literal URL") {
		t.Fatalf("status %q", msg)
	}
}

func TestProfileChangedWhileConfirmingAborts(t *testing.T) {
	h := refsHarness(t, readyChecker("work/url"))
	h.keys("l", "j", "j", "s", "enter")
	h.typeText("work/url")
	h.keys("enter", "enter")
	s := h.screen()
	if s.mode != modeRefConfirmReplace {
		t.Fatalf("mode %v", s.mode)
	}
	// Meanwhile another process adds a second literal of the same name.
	if err := h.store.SetVar("dev", "Url", "other"); err != nil {
		t.Fatal(err)
	}
	h.keys("y")
	if msg, isErr := h.status(); !isErr || msg != "profile changed meanwhile; try again" || s.mode != modeRefForm {
		t.Fatalf("status %q err=%v mode %v", msg, isErr, s.mode)
	}
	if v := h.vars("dev"); v["URL"] != "http://dev" || v["Url"] != "other" {
		t.Fatalf("vars %v", v)
	}
	if _, ok := h.secretsOf("dev")["URL"]; ok {
		t.Fatal("reference saved although the profile changed")
	}
}

func TestDeletedWhileConfirmingSavesNothing(t *testing.T) {
	h := refsHarness(t, missingChecker())
	h.keys("s")
	h.fillRef("NEW", "work/x", "")
	if err := h.store.Delete("dev"); err != nil {
		t.Fatal(err)
	}
	h.keys("y")
	if _, err := h.store.Get("dev"); err == nil {
		t.Fatal("the deleted profile was created again")
	}
	if msg, isErr := h.status(); !isErr || !strings.Contains(msg, "deleted meanwhile") || h.screen().mode != modeNormal {
		t.Fatalf("status %q mode %v", msg, h.screen().mode)
	}
}

func markRemote(t *testing.T, st *profile.Store, name string) {
	t.Helper()
	if err := st.Save(profile.Profile{Name: name, Vars: map[string]string{"HTTPS_PROXY": "http://parent.example:3128"}, RemoteWritten: true}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteWrittenProfileIsRefused(t *testing.T) {
	c := readyChecker("work/api")
	h := refsHarness(t, c)
	markRemote(t, h.store, "parent")
	h.screen().reload("parent")
	h.app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	h.keys("l", "s") // HTTPS_PROXY
	s := h.screen()
	v := h.view()
	if s.mode != modeNotice || !strings.Contains(v, "written from another machine") || !strings.Contains(v, "envmgr secrets ref parent HTTPS_PROXY <path>") {
		t.Fatalf("mode %v\n%s", s.mode, v)
	}
	h.keys("c")
	if len(h.copied) != 1 || h.copied[0] != "envmgr secrets ref parent HTTPS_PROXY <path>" {
		t.Fatalf("copied %v", h.copied)
	}
	if p, _ := h.store.Get("parent"); !p.RemoteWritten || len(p.Secrets) != 0 {
		t.Fatalf("profile changed: %+v", p)
	}
	if probes, _ := c.counts(); probes != 0 {
		t.Fatalf("gopass ran %d times", probes)
	}
}

// A profile whose config-server source the parent set: --accept-parent-values
// is refused for it (G3-21), so the notice offers `envmgr config accept`.
func TestRemoteWrittenParentSourceAdvisesConfigAccept(t *testing.T) {
	c := readyChecker("work/api")
	h := refsHarness(t, c)
	p := profile.Profile{Name: "parent", Vars: map[string]string{"HTTPS_PROXY": "http://parent.example:3128"}}
	p.AttachSource(profile.Source{Type: profile.SourceConfigServer, Server: "https://cfg.invalid", App: "billing", Env: "dev"}, true)
	p.RemoteWritten = true
	if err := h.store.Save(p); err != nil {
		t.Fatal(err)
	}
	h.screen().reload("parent")
	h.app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	h.keys("l", "s")
	s := h.screen()
	v := h.view()
	if s.mode != modeNotice || strings.Contains(v, "accept-parent-values") || strings.Contains(v, "secrets ref") ||
		!strings.Contains(v, "envmgr config accept parent") {
		t.Fatalf("mode %v\n%s", s.mode, v)
	}
	h.keys("c")
	if len(h.copied) != 1 || h.copied[0] != "envmgr config accept parent" {
		t.Fatalf("copied %v", h.copied)
	}
	if got, _ := h.store.Get("parent"); !got.RemoteWritten || len(got.Secrets) != 0 {
		t.Fatalf("profile changed: %+v", got)
	}
	if probes, _ := c.counts(); probes != 0 {
		t.Fatalf("gopass ran %d times", probes)
	}
}

// The mark set while the form is open (a parent pushed meanwhile): the save
// is refused, by the TUI's check and in any case by the store.
func TestRemoteWrittenMeanwhileIsRefused(t *testing.T) {
	h := refsHarness(t, readyChecker("work/new"))
	h.keys("s")
	h.fillRef("NEW", "work/new", "")
	// Listed: saved already. Now the same with the mark set before the save.
	h.keys("s")
	for _, v := range []string{"OTHER", "work/new"} {
		h.keys("ctrl+u")
		h.typeText(v)
		h.keys("enter")
	}
	p, _ := h.store.Get("dev")
	p.Secrets = nil
	p.Vars = map[string]string{"URL": "http://parent"}
	p.RemoteWritten = true
	if err := h.store.Save(p); err != nil {
		t.Fatal(err)
	}
	h.keys("enter")
	s := h.screen()
	if s.mode != modeNotice || !strings.Contains(h.view(), "No reference added to dev") {
		t.Fatalf("mode %v\n%s", s.mode, h.view())
	}
	if got, _ := h.store.Get("dev"); len(got.Secrets) != 0 || !got.RemoteWritten {
		t.Fatalf("profile %+v", got)
	}
}

func TestReferenceFormValidation(t *testing.T) {
	h := refsHarness(t, readyChecker("work/api"))
	h.keys("s")
	s := h.screen()
	for _, bad := range []string{"ENVMGR_X", "1BAD", ""} {
		h.keys("ctrl+u")
		h.typeText(bad)
		h.keys("enter")
		if _, isErr := h.status(); !isErr || s.ref.focus != refFieldVar {
			t.Fatalf("%q accepted", bad)
		}
	}
	h.keys("ctrl+u")
	h.typeText("OK")
	h.keys("enter", "enter") // empty path
	if msg, isErr := h.status(); !isErr || !strings.Contains(msg, "secret path is empty") || s.ref.focus != refFieldPath {
		t.Fatalf("status %q focus %d", msg, s.ref.focus)
	}
	h.typeText("work/api")
	h.keys("enter")
	h.typeText("-o")
	h.keys("enter")
	if msg, isErr := h.status(); !isErr || !strings.Contains(msg, `cannot start with "-"`) || s.mode != modeRefForm {
		t.Fatalf("status %q mode %v", msg, s.mode)
	}
	if _, ok := h.secretsOf("dev")["OK"]; ok {
		t.Fatal("saved an invalid reference")
	}
}

func TestPasswordFieldHint(t *testing.T) {
	h := refsHarness(t, readyChecker("work/api"))
	h.app.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	h.keys("s", "tab", "tab")
	h.typeText("password")
	if v := h.view(); !strings.Contains(v, `"password" means a field with that name`) {
		t.Fatalf("no hint:\n%s", v)
	}
}

func TestSInHostsSectionPointsToVariables(t *testing.T) {
	h := refsHarness(t, readyChecker())
	h.keys("l", "tab", "s")
	if msg, _ := h.status(); msg != "references belong to Variables (tab)" || h.screen().mode != modeNormal {
		t.Fatalf("status %q mode %v", msg, h.screen().mode)
	}
}

func TestPathPicker(t *testing.T) {
	c := readyChecker("work/api", "work/db", "evil\x1b[31mred")
	h := refsHarness(t, c)
	h.keys("s", "ctrl+l")
	s := h.screen()
	v := h.view()
	if s.mode != modeRefPicker || !strings.Contains(v, "work/db") || !strings.Contains(v, `evil\x1b[31mred`) || strings.Contains(v, "\x1b") {
		t.Fatalf("mode %v\n%q", s.mode, v)
	}
	h.typeText("db")
	if len(s.ref.picker.shown) != 1 {
		t.Fatalf("filtered %v", s.ref.picker.shown)
	}
	h.keys("enter")
	if s.mode != modeRefForm || s.refPath.Value() != "work/db" || s.ref.focus != refFieldPath {
		t.Fatalf("mode %v path %q", s.mode, s.refPath.Value())
	}
	// gopass not usable: the reason, and typing by hand still works.
	c.set(func(f *fakeChecker) { f.info, f.probeErr = cInfoNone, secrets.ErrNotInstalled })
	h.keys("ctrl+l")
	if v := h.view(); !strings.Contains(v, "gopass was not found") || !strings.Contains(v, "type the path there") {
		t.Fatalf("problem:\n%s", v)
	}
	h.keys("esc")
	if s.mode != modeRefForm || s.refPath.Value() != "work/db" {
		t.Fatalf("mode %v path %q", s.mode, s.refPath.Value())
	}
}

var cInfoNone = secrets.StoreInfo{}

// The listing check runs in the background; esc returns to the form, stops
// the check and a late result is dropped.
func TestPathCheckIsCancellable(t *testing.T) {
	started, returned := make(chan struct{}, 1), make(chan struct{}, 1)
	c := &fakeChecker{probe: func(ctx context.Context) (secrets.StoreInfo, error) {
		started <- struct{}{}
		<-ctx.Done()
		returned <- struct{}{}
		return secrets.StoreInfo{}, ctx.Err()
	}}
	h := refsHarness(t, c)
	h.keys("s")
	for _, v := range []string{"X", "work/x"} {
		h.keys("ctrl+u")
		h.typeText(v)
		h.keys("enter")
	}
	h.hold = true
	h.keys("enter")
	s := h.screen()
	if s.mode != modeRefChecking || len(h.held) != 1 {
		t.Fatalf("mode %v held %d", s.mode, len(h.held))
	}
	msgs := h.runHeld()
	waitSignal(t, started, "the listing")
	if v := h.view(); !strings.Contains(v, "checking the path in gopass (never decrypts)") {
		t.Fatalf("progress:\n%s", v)
	}
	h.keys("enter", "y") // ignored while checking
	h.keys("esc")
	if s.mode != modeRefForm || s.status != "path check cancelled; nothing was saved" {
		t.Fatalf("mode %v status %q", s.mode, s.status)
	}
	waitSignal(t, returned, "the listing to stop")
	h.hold = false
	h.send(recvMsg(t, msgs, "the work function"))
	if s.mode != modeRefForm || s.ref.question != nil {
		t.Fatalf("late result used: mode %v", s.mode)
	}
	// Mashing esc: closes the form, then stays in the TUI.
	h.keys("esc", "esc")
	if h.quit || s.mode != modeNormal {
		t.Fatalf("quit=%v mode %v", h.quit, s.mode)
	}
	if _, ok := h.secretsOf("dev")["X"]; ok {
		t.Fatal("saved after cancel")
	}
	if err := h.app.Shutdown(time.Second); err != nil {
		t.Fatal(err)
	}
}

// Every reference mode fits every size.
func TestReferenceModesFitAnySize(t *testing.T) {
	sizes := [][2]int{{120, 40}, {80, 24}, {60, 15}, {59, 14}, {40, 10}, {30, 8}, {24, 6}, {20, 5}, {10, 3}}
	modes := map[string]func(h *harness){
		"form":     func(h *harness) { h.keys("l", "e") },
		"picker":   func(h *harness) { h.keys("s", "ctrl+l") },
		"unlisted": func(h *harness) { h.keys("s"); h.fillRef("A_LONG_VARIABLE_NAME", `not\listed\path`, "password") },
		"replace":  func(h *harness) { h.keys("s"); h.fillRef("url", "work/api", "") },
		"remote":   func(h *harness) { markRemote(h.t, h.store, "dev"); h.screen().reload("dev"); h.keys("s") },
	}
	for name, open := range modes {
		for _, sz := range sizes {
			h := refsHarness(t, readyChecker("work/api", "work/db", "a/very/long/path/name/in/the/store/that/does/not/fit"))
			h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			open(h)
			checkFits(t, h.view(), sz[0], sz[1], name)
			if (name == "unlisted" || name == "replace") && sz[0] >= tinyWidth && sz[1] >= tinyHeight {
				if body := h.screen().View(sz[0], sz[1]-3); !strings.Contains(body, "(y/n)") && !strings.Contains(body, "y/n") {
					t.Errorf("%s %v: question cut:\n%s", name, sz, body)
				}
			}
		}
	}
}
