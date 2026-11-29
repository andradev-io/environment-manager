package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// A user pressing esc several times to cancel an activation stays in the
// TUI: after esc cancelled running work, esc does not quit until another key
// was pressed.
func TestEscPressedRepeatedlyToCancelDoesNotQuit(t *testing.T) {
	p := newBlockingProvider(1)
	h := newSecretsHarness(t, shell.Bash, false, p)
	h.hold = true
	h.keys("enter")
	msgs := h.runHeld()
	waitSignal(t, p.started, "the read to start")
	h.hold = false
	h.keys("esc", "esc", "esc")
	if h.quit || h.screen().mode != modeNormal {
		t.Fatalf("quit=%v mode=%v", h.quit, h.screen().mode)
	}
	h.send(recvMsg(t, msgs, "the work function"))
	// Another key ends the hold; esc quits again as usual.
	h.keys("j", "esc")
	if !h.quit || h.app.Result() != (Result{}) {
		t.Fatalf("quit=%v result=%+v", h.quit, h.app.Result().Action)
	}
}

// After ctrl+c no result may produce code: a late successful read and the
// ExitMsg it would have caused change nothing.
func TestNoCodeAfterQuit(t *testing.T) {
	h := newSecretsHarness(t, shell.Bash, false, newBlockingProvider(1))
	h.hold = true
	h.keys("enter")
	gen := h.screen().act.job.gen
	h.hold = false
	h.keys("ctrl+c")
	if !h.quit {
		t.Fatal("ctrl+c did not quit")
	}
	late := activationDoneMsg{gen: gen, resolved: profile.Profile{Name: "dev", Vars: map[string]string{"API_KEY": tuiAPISecret}}}
	if _, cmd := h.app.Update(late); cmd != nil {
		if msg := cmd(); msg != nil {
			h.app.Update(msg)
		}
	}
	h.app.Update(ExitMsg{Result: Result{Action: ActionActivate, Profile: "dev", Code: "export API_KEY=x\n"}})
	if res := h.app.Result(); res != (Result{}) {
		t.Fatalf("result after quit: %v", res.Action)
	}
	if _, cmd := h.app.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("a key after quit returned a command")
	}
}
