package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// The confirmation gate of the install review: y runs only while the review
// is what the terminal shows, with the elevation warning in full, command
// lines on screen, and every command line seen once.

// reviewAll draws the review and pages through it until y is allowed, as a
// person reading it would.
func reviewAll(t *testing.T, h *harness) {
	t.Helper()
	s := h.secretsScreen()
	for range 200 {
		h.view()
		if s.inst.confirmable {
			return
		}
		h.keys("f")
	}
	t.Fatalf("the review never allowed y: %q\n%s", s.inst.why, h.view())
}

func TestInstallYNeedsEveryCommandSeenAndTheWarningPinned(t *testing.T) {
	inst := &fakeInstaller{plan: longPlan(80)}
	h, _, _, ran := installTab(t, inst)
	s := h.secretsScreen()
	h.keys("i")
	v := h.view()
	if !strings.Contains(v, "ADMINISTRATOR RIGHTS") || strings.Contains(v, "y install") || !strings.Contains(v, "y works once every command was on screen") {
		t.Fatalf("top:\n%s", v)
	}
	h.keys("y")
	if msg, isErr := s.Status(); len(*ran) != 0 || !isErr || !strings.Contains(msg, "scroll through every command first") {
		t.Fatalf("y at the top: ran %d status %q", len(*ran), msg)
	}
	// G jumps over the middle: the warning stays pinned, y still waits.
	h.keys("G")
	v = h.view()
	if !strings.Contains(v, "pkg80") || !strings.Contains(v, "ADMINISTRATOR RIGHTS") || !strings.Contains(v, "you may be asked for a") {
		t.Fatalf("end:\n%s", v)
	}
	h.keys("y")
	if len(*ran) != 0 {
		t.Fatal("y ran with the middle of the list never shown")
	}
	// Scrolled through: y runs, and the warning was on screen the whole time.
	h.keys("g")
	for range 200 {
		v = h.view()
		if !strings.Contains(v, "ADMINISTRATOR RIGHTS") {
			t.Fatalf("warning scrolled away:\n%s", v)
		}
		if s.inst.confirmable {
			break
		}
		h.keys("j")
	}
	if !strings.Contains(v, "y install") || !strings.Contains(h.app.helpBar(s, 120), "y install") {
		t.Fatalf("no y offer after reading:\n%s", v)
	}
	h.keys("y")
	if len(*ran) != 1 {
		t.Fatalf("ran %d", len(*ran))
	}
}

// Sizes where the warning and a command line cannot both show: y never runs,
// at the top or after G, and the screen says why.
func TestInstallYDoesNothingWhenThePlanDoesNotFit(t *testing.T) {
	for _, sz := range [][2]int{{24, 6}, {30, 7}, {40, 8}} {
		for _, keys := range [][]string{nil, {"G"}, {"j", "j"}} {
			name := fmt.Sprintf("%dx%d %v", sz[0], sz[1], keys)
			inst := &fakeInstaller{plan: longPlan(40)}
			h, _, _, ran := installTab(t, inst)
			h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			h.keys("i")
			h.view()
			for _, k := range keys {
				h.keys(k)
				h.view()
			}
			v := h.view()
			checkFits(t, v, sz[0], sz[1], name)
			h.keys("y")
			s := h.secretsScreen()
			if len(*ran) != 0 {
				t.Fatalf("%s: y ran:\n%s", name, v)
			}
			if msg, isErr := s.Status(); !isErr || !strings.HasPrefix(msg, "y did nothing") {
				t.Fatalf("%s: status %q", name, msg)
			}
			if strings.Contains(v, "pkg") && (!strings.Contains(v, "ADMINISTRATOR") || !strings.Contains(v, "password.")) {
				t.Fatalf("%s: a command shown without the whole warning:\n%s", name, v)
			}
		}
	}
	// 24x6 in particular: too small for the plan, said on screen.
	h, _, _, _ := installTab(t, &fakeInstaller{plan: longPlan(40)})
	h.app.Update(tea.WindowSizeMsg{Width: 24, Height: 6})
	h.keys("i")
	if v := h.view(); !strings.Contains(strings.ReplaceAll(v, "\n", " "), "too small") {
		t.Fatalf("24x6:\n%s", v)
	}
}

// Below the TUI's minimum the app draws only its too-small message: a review
// read before at a larger size does not count.
func TestInstallYDoesNothingOnTheTooSmallScreen(t *testing.T) {
	for _, sz := range [][2]int{{23, 5}, {1, 1}, {80, 5}, {23, 40}} {
		inst := &fakeInstaller{plan: longPlan(3)}
		h, _, _, ran := installTab(t, inst)
		h.keys("i")
		reviewAll(t, h)
		h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		if v := h.view(); !strings.Contains(v, "too") && sz[0]*sz[1] > 1 {
			t.Fatalf("%v: not the too-small screen:\n%s", sz, v)
		}
		h.keys("y")
		if len(*ran) != 0 {
			t.Fatalf("%v: y ran on the too-small screen", sz)
		}
		if msg, _ := h.secretsScreen().Status(); msg != installNotOnScreen {
			t.Fatalf("%v: status %q", sz, msg)
		}
		// Back to a usable size: drawn again, y works (nothing to scroll).
		h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		h.view()
		h.keys("y")
		if len(*ran) != 1 {
			t.Fatalf("%v: y after enlarging: ran %d", sz, len(*ran))
		}
	}
}

// A resize that was not drawn yet, and the help overlay, are not the review.
func TestInstallYNeedsTheCurrentFrame(t *testing.T) {
	inst := &fakeInstaller{plan: longPlan(3)}
	h, _, _, ran := installTab(t, inst)
	h.keys("i")
	h.keys("y") // never drawn
	if len(*ran) != 0 || h.secretsScreen().status != installNotOnScreen {
		t.Fatalf("y before the first draw: ran %d status %q", len(*ran), h.secretsScreen().status)
	}
	reviewAll(t, h)
	h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30}) // same size, not drawn yet
	h.keys("y")
	if len(*ran) != 0 {
		t.Fatal("y ran before the resized frame was drawn")
	}
	// The review captures the keys: ? opens no help overlay over it.
	h.keys("?")
	if h.app.showHelp {
		t.Fatal("help overlay opened over the review")
	}
	h.view()
	h.keys("y")
	if len(*ran) != 1 {
		t.Fatalf("ran %d", len(*ran))
	}
}

// A narrower terminal wraps the list differently: it must be read again.
func TestInstallWidthChangeNeedsAnotherRead(t *testing.T) {
	inst := &fakeInstaller{plan: longPlan(80)}
	h, _, _, ran := installTab(t, inst)
	h.keys("i")
	reviewAll(t, h)
	h.app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	h.keys("g")
	h.view()
	h.keys("y")
	if len(*ran) != 0 {
		t.Fatal("y ran after a width change without reading again")
	}
	reviewAll(t, h)
	h.keys("y")
	if len(*ran) != 1 {
		t.Fatalf("ran %d", len(*ran))
	}
}

// Item: a plan without elevated steps must not claim that nothing needs
// administrator rights when its lines say Windows may ask.
func TestInstallNonElevatedHeaderDoesNotContradictTheLines(t *testing.T) {
	inst := &fakeInstaller{plan: secretcheck.InstallPlan{Lines: []string{
		"Install (in this order):",
		"  gopass (winget): winget install --exact --id gopass.gopass --source winget (Windows may ask for administrator permission)",
	}}}
	h, _, _, _ := installTab(t, inst)
	h.keys("i")
	v := h.view()
	if strings.Contains(v, "No command needs administrator rights") || strings.Contains(v, "ADMINISTRATOR RIGHTS") {
		t.Fatalf("contradicting header:\n%s", v)
	}
	if !strings.Contains(v, "a package manager may still ask for permission") || !strings.Contains(v, "Windows may ask for administrator") {
		t.Fatalf("view:\n%s", v)
	}
}

// A manual plan that finds gopass already installed (by a manager, not on
// this PATH) says what to do.
func TestInstallManualAlreadyInstalledText(t *testing.T) {
	inst := &fakeInstaller{plan: secretcheck.InstallPlan{Manual: true, Lines: []string{"Already present: gopass (winget)"}}}
	h, _, _, ran := installTab(t, inst)
	h.app.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	h.keys("i")
	v := h.view()
	if !strings.Contains(v, "this terminal does not find it on PATH: open a new terminal") || strings.Contains(v, "y install   n") {
		t.Fatalf("view:\n%s", v)
	}
	h.keys("y")
	if len(*ran) != 0 {
		t.Fatal("manual plan ran")
	}
}
