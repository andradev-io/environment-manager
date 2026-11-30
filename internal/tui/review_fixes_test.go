package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Fixes after the first review of E2/E3.

// 1. An empty (or blank) clone URL never runs anything: SetupCommand would
// build "gopass setup" for "", labelled "gopass clone".
func TestSetupCloneRefusesAnEmptyURL(t *testing.T) {
	for _, typed := range []string{"", "   "} {
		h, _, _, ran := setupHarness(t)
		h.keys("s", "c")
		h.typeText(typed)
		h.keys("enter")
		s := h.secretsScreen()
		msg, isErr := s.Status()
		if len(*ran) != 0 || !isErr || s.mode != secretsSetupURL || !strings.Contains(msg, "clone URL") {
			t.Fatalf("%q: ran %d status %q err=%v mode %v", typed, len(*ran), msg, isErr, s.mode)
		}
	}
	// Defence in depth: an empty URL reaching the start of a clone runs nothing.
	h, _, _, ran := setupHarness(t)
	h.keys("s")
	s := h.secretsScreen()
	s.clone, s.cloneURL = true, ""
	h.run(s.startSetupStatus())
	if msg, isErr := s.Status(); len(*ran) != 0 || !isErr || !strings.Contains(msg, "clone URL") {
		t.Fatalf("ran %d status %q", len(*ran), msg)
	}
}

// corruptProfile makes dev unreadable on disk.
func corruptProfile(t *testing.T, h *harness) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.store.Dir, "profiles", "dev.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// 3 and 4. The profile becomes unreadable before the listing result, or
// before y: back to the form with the error (once, without a doubled
// prefix), nothing saved.
func TestUnreadableProfileDuringSaveReturnsToTheForm(t *testing.T) {
	t.Run("before the listing result", func(t *testing.T) {
		h := refsHarness(t, readyChecker("work/new"))
		h.keys("s")
		for _, v := range []string{"NEW", "work/new"} {
			h.keys("ctrl+u")
			h.typeText(v)
			h.keys("enter")
		}
		h.hold = true
		h.keys("enter")
		msgs := h.runHeld()
		corruptProfile(t, h)
		h.hold = false
		h.send(recvMsg(t, msgs, "the listing"))
		assertBackInFormWithError(t, h)
	})
	t.Run("before y on an unlisted path", func(t *testing.T) {
		h := refsHarness(t, readyChecker())
		h.keys("s")
		h.fillRef("NEW", "work/new", "")
		if h.screen().mode != modeRefConfirmUnlisted {
			t.Fatalf("mode %v", h.screen().mode)
		}
		corruptProfile(t, h)
		h.keys("y")
		assertBackInFormWithError(t, h)
	})
}

func assertBackInFormWithError(t *testing.T, h *harness) {
	t.Helper()
	s := h.screen()
	msg, isErr := s.Status()
	if s.mode != modeRefForm || s.ref.job != nil || s.ref.question != nil || !isErr {
		t.Fatalf("mode %v job %v question %q status %q", s.mode, s.ref.job, s.ref.question, msg)
	}
	if strings.Count(msg, `profile "dev"`) > 1 || !strings.Contains(msg, "nothing was saved") {
		t.Fatalf("status %q", msg)
	}
	if v := h.view(); !strings.Contains(v, `Secret reference in "dev"`) {
		t.Fatalf("form not shown:\n%s", v)
	}
}

// 5. Values that would be saved or run are never altered silently, and raw
// control or bidi text is never drawn.
func TestPickedNameWithControlOrBidiIsRefused(t *testing.T) {
	for _, name := range []string{"work/\x1b[31mred", "work/a\tb", "work/\u202eevil"} {
		h := refsHarness(t, readyChecker(name))
		h.keys("s", "ctrl+l", "enter")
		s := h.screen()
		msg, isErr := s.Status()
		if s.mode != modeRefPicker || !isErr || s.refPath.Value() != "" || !strings.Contains(msg, printable(name)) {
			t.Fatalf("%q: mode %v path %q status %q", name, s.mode, s.refPath.Value(), msg)
		}
		assertNoRawControl(t, h.view())
	}
}

func TestStoredReferenceWithBidiIsNotLoadedIntoTheForm(t *testing.T) {
	h := refsHarness(t, readyChecker())
	if err := h.store.SetSecret("dev", "API_KEY", gopassRef("work/\u202eevil", "")); err != nil {
		t.Fatal(err)
	}
	h.screen().reload("dev")
	h.keys("l", "e")
	s := h.screen()
	msg, isErr := s.Status()
	if s.mode != modeNormal || !isErr || !strings.Contains(msg, `\u202e`) || !strings.Contains(msg, "envmgr secrets ref dev API_KEY") {
		t.Fatalf("mode %v status %q", s.mode, msg)
	}
	assertNoRawControl(t, h.view())
}

func TestTypedOrPastedControlTextIsRefused(t *testing.T) {
	h := refsHarness(t, readyChecker())
	h.keys("s", "tab")
	for _, text := range []string{"work/\u202eevil", "a\tb", "a\x1bb"} {
		h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
		s := h.screen()
		if msg, isErr := s.Status(); !isErr || s.refPath.Value() != "" || !strings.Contains(msg, "nothing was inserted") {
			t.Fatalf("%q: path %q status %q", text, s.refPath.Value(), msg)
		}
		assertNoRawControl(t, h.view())
	}
	h.typeText("work/ok")
	if h.screen().refPath.Value() != "work/ok" {
		t.Fatalf("plain text refused: %q", h.screen().refPath.Value())
	}
}

func TestCloneURLWithControlTextIsRefused(t *testing.T) {
	h, _, _, ran := setupHarness(t)
	h.keys("s", "c")
	h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("https://example.test/\x1bpass.git"), Paste: true})
	s := h.secretsScreen()
	msg, isErr := s.Status()
	if !isErr || s.urlInput.Value() != "" || strings.Contains(msg, "example.test") {
		t.Fatalf("value %q status %q", s.urlInput.Value(), msg)
	}
	h.keys("enter")
	if len(*ran) != 0 {
		t.Fatalf("ran %v", (*ran)[0].cmd.Args)
	}
}

func assertNoRawControl(t *testing.T, v string) {
	t.Helper()
	for _, r := range v {
		if r != '\n' && (r < 0x20 || r == 0x7f || r == '\u202e') {
			t.Fatalf("raw %U drawn:\n%q", r, v)
		}
	}
}

// 6. A gopass stopped by Ctrl-C or a signal is reported as interrupted, not
// as "exit code -1".
func TestTerminalCommandReportsAnInterruptedChild(t *testing.T) {
	term, err := os.CreateTemp(t.TempDir(), "term")
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecChildHelper$")
	cmd.Env = append(os.Environ(), "ENVMGR_TUI_EXEC_CHILD=interrupted")
	tc, _ := newTerminalCommand(cmd, term, "gopass setup")
	in, keys, _ := os.Pipe()
	defer in.Close()
	tc.SetStdin(in)
	keys.Close()
	runErr := tc.Run()
	var exit *exec.ExitError
	if !errors.As(runErr, &exit) {
		t.Fatalf("err %v", runErr)
	}
	out := readTerm(t, term)
	if !strings.Contains(out, "gopass setup was interrupted") || strings.Contains(out, "-1") {
		t.Fatalf("%s: %s", runtime.GOOS, out)
	}
	if got := endedText("gopass setup", runErr); !strings.Contains(got, "was interrupted") {
		t.Fatalf("endedText %q", got)
	}
}
