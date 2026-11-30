package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// The install action of the Secrets tab (phase 5, work package F): the i key
// installs gopass through env.installer (secretcheck.Installer) when gopass
// is missing. The flow:
//
//  1. Plan runs in the background (it asks package managers; it changes
//     nothing), cancellable with esc. The Installer is stateful (Command runs
//     what the last Plan returned), so no new Plan starts before the previous
//     call has returned, even a cancelled one.
//  2. Every line of the plan is shown, escaped and scrollable, with the
//     elevation stated. A Manual plan shows instructions and offers no run.
//     The confirmation defaults to no: only y runs.
//  3. Command runs through the exec.go wrapper: the child's stdout and stderr
//     are the terminal (envmgr's stderr, never its stdout), and the wrapper
//     waits for Enter. The child's exit code is mapped to a status line and
//     gopass is checked again.

// secretsInstall is the state of the install action.
type secretsInstall struct {
	// job is the last Plan call. It is kept after a cancel until the call
	// returned (job.done), so that no second Plan overlaps it.
	job  *job
	plan secretcheck.InstallPlan
	// offset is the first body line shown in the review; rows and lines are
	// the body height and length of the last drawn review (for the keys).
	offset, rows, lines int

	// The confirmation gate (installView decides it while drawing): y runs
	// only when the last review drawn is what is on screen now (drawnFrame is
	// env.frame), and that drawing showed the elevation warning in full,
	// showed command lines, and every command line had been on screen.
	drawnFrame  uint64
	confirmable bool
	why         string // why y does nothing in that drawing
	// seen marks the body lines that were on screen, for the wrapping width
	// seenW (another width wraps differently, so it starts again).
	seen  []bool
	seenW int
}

// installElevatedText is pinned above the scrolling list of an elevated plan.
const installElevatedText = "ADMINISTRATOR RIGHTS: some of these commands run elevated (sudo or an administrator terminal); you may be asked for a password."

// installNotOnScreen is why y does nothing when the review is not what the
// terminal shows (too small for the TUI, the help overlay, a resize not drawn).
const installNotOnScreen = "y did nothing: the plan is not on screen (the terminal is too small, or was just resized); enlarge it to review the plan"

// installPlanMsg is the result of installer.Plan.
type installPlanMsg struct {
	gen  uint64
	plan secretcheck.InstallPlan
	err  error
}

// installDoneMsg: the handed-over install ended (err from its Run).
type installDoneMsg struct{ err error }

// installName is how the run is named in the terminal and the status line.
const installName = "gopass install"

// installShown: the i key is offered (the help bar and the header hint).
// UnknownVersion and TooOld get no offer: a program called gopass is there.
func (s *secretsScreen) installShown() bool {
	return s.env.installer != nil && s.checked && s.report.Status.State == secretcheck.NotInstalled
}

// planReturned: no Plan call is running (none was made, or the last one has
// returned or was cancelled before it began).
func (s *secretsScreen) planReturned() bool {
	if s.inst.job == nil {
		return true
	}
	select {
	case <-s.inst.job.done:
		return true
	default:
		return false
	}
}

// startInstall starts the plan when an install makes sense.
func (s *secretsScreen) startInstall() tea.Cmd {
	if s.env.installer == nil {
		return nil // not offered: the key does nothing
	}
	st := s.report.Status
	switch {
	case s.check != nil:
		s.setStatus("wait for the check to finish (esc cancels it)", true)
		return nil
	case !s.checked:
		s.setStatus("gopass was not checked yet; press c", true)
		return nil
	case st.State == secretcheck.Ready, st.State == secretcheck.NoStore:
		s.setStatus("gopass is already installed", true)
		return nil
	case st.State != secretcheck.NotInstalled:
		s.setStatus("envmgr installs gopass only when it is missing: "+printable(secretcheck.Hint(st)), true)
		return nil
	case s.env.terminal == nil:
		s.setStatus("the install needs the terminal for its questions; run in your shell: "+s.env.command+" secrets install", true)
		return nil
	case !s.planReturned():
		s.setStatus("the previous install plan is still stopping; press i again in a moment", true)
		return nil
	}
	inst := s.env.installer
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		p, err := inst.Plan(ctx)
		return installPlanMsg{gen: gen, plan: p, err: err}
	})
	s.inst = secretsInstall{job: jb}
	s.mode = secretsInstallPlanning
	s.setStatus("", false)
	return tea.Batch(cmd, s.tickCmd(jb.gen))
}

func (s *secretsScreen) updateInstallPlanning(km tea.KeyMsg) tea.Cmd {
	if km.String() != "esc" {
		return nil // i pressed again, q, tab...: the plan keeps running
	}
	s.env.jobs.cancel(s.inst.job) // the job stays: planReturned waits for it
	s.env.holdEsc()
	s.mode = secretsNormal
	s.setStatus("install planning cancelled; nothing was installed", false)
	return nil
}

func (s *secretsScreen) finishInstallPlan(msg installPlanMsg) tea.Cmd {
	if s.mode != secretsInstallPlanning || s.inst.job == nil || s.inst.job.gen != msg.gen {
		return nil // cancelled or stale: the result is dropped
	}
	s.mode = secretsNormal
	switch {
	case errors.Is(msg.err, context.Canceled), errors.Is(msg.err, context.DeadlineExceeded):
		s.setStatus("install planning cancelled; nothing was installed", false)
		return nil
	case msg.err != nil:
		s.setStatus("cannot plan the gopass install: "+printable(msg.err.Error()), true)
		return nil
	}
	s.inst.plan = msg.plan
	s.inst.offset, s.inst.seen, s.inst.confirmable, s.inst.drawnFrame = 0, nil, false, 0
	s.mode = secretsInstallReview
	s.setStatus("", false)
	return nil
}

// installRunnable: the reviewed plan has something to run.
func (s *secretsScreen) installRunnable() bool {
	return !s.inst.plan.Manual && len(s.inst.plan.Lines) > 0
}

func (s *secretsScreen) updateInstallReview(km tea.KeyMsg) tea.Cmd {
	page := max(s.inst.rows, 1)
	last := max(s.inst.lines-s.inst.rows, 0)
	if s.inst.lines == 0 {
		last = 1 << 30 // not drawn yet: installView clamps the offset
	}
	switch km.String() {
	case "up", "k":
		s.inst.offset = clamp(s.inst.offset-1, 0, last)
	case "down", "j":
		s.inst.offset = clamp(s.inst.offset+1, 0, last)
	case "pgup", "b":
		s.inst.offset = clamp(s.inst.offset-page, 0, last)
	case "pgdown", " ", "space", "f":
		s.inst.offset = clamp(s.inst.offset+page, 0, last)
	case "home", "g":
		s.inst.offset = 0
	case "end", "G":
		s.inst.offset = last
	case "y", "Y":
		switch {
		case !s.installRunnable():
			s.setStatus("these are instructions only; nothing can be run from here", true)
			return nil
		case s.inst.drawnFrame == 0 || s.inst.drawnFrame != s.env.frame:
			s.setStatus(installNotOnScreen, true)
			return nil
		case !s.inst.confirmable:
			s.setStatus("y did nothing: "+s.inst.why, true)
			return nil
		}
		return s.runInstall()
	case "n", "N", "esc", "enter", "q":
		runnable := s.installRunnable()
		s.mode = secretsNormal
		s.inst.plan = secretcheck.InstallPlan{}
		if runnable {
			s.setStatus("nothing was installed", false)
		} else {
			s.setStatus("", false)
		}
	}
	return nil
}

// runInstall hands the terminal to the installer's command (the plan just
// confirmed).
func (s *secretsScreen) runInstall() tea.Cmd {
	elevated := s.inst.plan.Elevated
	s.mode = secretsNormal
	s.inst.plan = secretcheck.InstallPlan{}
	if s.env.terminal == nil {
		s.setStatus("nothing was installed: the install needs the terminal; run in your shell: "+s.env.command+" secrets install", true)
		return nil
	}
	cmd, err := s.env.installer.Command(context.Background())
	switch {
	case err != nil:
		s.setStatus("nothing was installed: "+printable(err.Error()), true)
		return nil
	case cmd == nil:
		s.setStatus("nothing was installed: the installer gave no command", true)
		return nil
	}
	cmd.Stdin = nil // Bubble Tea's terminal input (exec.go), never a reader set elsewhere
	intro := []string{"installing gopass as planned; sudo and the package managers may ask questions here"}
	if elevated {
		intro = append(intro, "some commands need administrator rights")
	}
	tc, err := newTerminalCommand(cmd, s.env.terminal, installName, intro...)
	if err != nil {
		s.setStatus("nothing was installed: "+err.Error(), true)
		return nil
	}
	s.setStatus("", false)
	return s.env.exec(tc, func(err error) tea.Msg { return installDoneMsg{err: err} })
}

// finishInstall says how the install ended and checks gopass again.
func (s *secretsScreen) finishInstall(msg installDoneMsg) tea.Cmd {
	cmd := s.startCheck()
	s.setStatus(installOutcome(msg.err))
	return cmd
}

// installOutcome maps the child's end to the status line (phase 5 section 5:
// 0 finished, 3 not finished, 2 nothing installed, 130 interrupted, anything
// else failed).
func installOutcome(err error) (string, bool) {
	var exit *exec.ExitError
	if err == nil {
		return installName + " finished; checking again", false
	}
	if !errors.As(err, &exit) {
		return installName + " could not be run: " + printable(err.Error()) + "; checking again", true
	}
	switch code := exit.ExitCode(); {
	case code == 3:
		return "not finished: follow the instructions; checking again", false
	case code == 2:
		return "nothing was installed (the plan changed or was refused); press i to review again", true
	case code == 130, code == -1, uint32(code) == windowsCtrlCExit:
		return installName + " was interrupted; checking again", true
	default:
		return fmt.Sprintf("%s failed (exit code %d); checking again", installName, code), true
	}
}

// reviewLine is one line of the review before wrapping; cmd marks a line of
// the plan.
type reviewLine struct {
	text string
	cmd  bool
}

// installBody is the scrolling part of the review: every line of the plan,
// escaped. The elevation warning is not here: installView pins it.
func (s *secretsScreen) installBody() []reviewLine {
	p := s.inst.plan
	var out []reviewLine
	switch {
	case p.Manual:
		out = append(out, reviewLine{text: "envmgr has nothing it may run here. What the package check found, and what to do yourself:"}, reviewLine{})
	case len(p.Lines) == 0:
		out = append(out, reviewLine{text: "nothing to install: the plan has no commands"})
	default:
		if !p.Elevated {
			// Not "no administrator rights": a manager may still ask (winget's
			// UAC prompt is noted on its lines).
			out = append(out, reviewLine{text: "envmgr starts none of these commands as administrator; a package manager may still ask for permission (see the notes on the lines)."})
		}
		out = append(out, reviewLine{text: "These commands will run, in this order; package managers may still ask questions:"}, reviewLine{})
	}
	for _, l := range p.Lines {
		out = append(out, reviewLine{text: "  " + printable(l), cmd: true})
	}
	if p.Manual {
		out = append(out, reviewLine{}, reviewLine{text: "If gopass is listed as already installed, this terminal does not find it on PATH: open a new terminal, then check again with c (on Windows, programs started before an install do not see the new PATH)."})
	}
	return out
}

func (s *secretsScreen) installReviewHelp() []Hint {
	switch {
	case s.installRunnable() && s.inst.confirmable:
		return []Hint{{"y", "install"}, {"n", "cancel"}, {"j/k", "scroll"}}
	case s.installRunnable():
		return []Hint{{"n", "cancel"}, {"j/k", "scroll"}}
	}
	return []Hint{{"esc", "close"}, {"j/k", "scroll"}}
}

// reviewFrame is one layout of the review for a footer height.
type reviewFrame struct {
	rows, offset int
	visibleCmd   bool // a command line is in the window
	allSeen      bool // every command line was on screen, this window included
	footer       string
}

// installView draws the planning wait or the review, and decides whether y
// may run (the gate of secretsInstall). Nothing is cut: the elevation warning
// is pinned in full under the title, the list wraps and scrolls, and the
// footer wraps. y needs this drawing to show the whole warning, at least one
// command line, and every command line to have been on screen once (at this
// width): the person confirms what they could read, not what scrolled past
// unseen or never fitted.
func (s *secretsScreen) installView(w, h int) string {
	st := s.env.styles
	s.inst.drawnFrame = s.env.frame
	s.inst.confirmable, s.inst.why = false, ""
	if s.mode == secretsInstallPlanning {
		lines := []string{st.PaneTitle.Render(fit("Install gopass", w))}
		for _, l := range wrapLines("planning: envmgr asks the package managers what would run; nothing is installed yet. esc cancels.", w) {
			lines = append(lines, st.Dim.Render(l))
		}
		return block(lines, w, h)
	}
	runnable := s.installRunnable()
	title := "Install gopass"
	if s.inst.plan.Manual {
		title = "Install gopass: instructions"
	}
	var pinned []string
	if runnable && s.inst.plan.Elevated {
		for _, wl := range wrapLines(installElevatedText, w) {
			pinned = append(pinned, st.Error.Render(wl))
		}
	}
	var body []string
	var isCmd []bool
	for _, l := range s.installBody() {
		for _, wl := range wrapLines(l.text, w) {
			body = append(body, wl)
			isCmd = append(isCmd, l.cmd)
		}
	}
	if s.inst.seenW != w || len(s.inst.seen) != len(body) {
		s.inst.seen, s.inst.seenW = make([]bool, len(body)), w
	}

	var f reviewFrame
	var footer []string
	for fh := 1; fh <= h; {
		f = s.reviewLayout(body, isCmd, h-1-len(pinned)-fh, runnable)
		footer = wrapLines(f.footer, w)
		if len(footer) <= fh {
			break
		}
		fh = len(footer)
	}
	if f.rows < 1 {
		s.inst.rows, s.inst.lines = 1, len(body)
		s.inst.why = "the terminal is too small to show the plan; enlarge it"
		msg := "Install gopass: the terminal is too small to show the plan. Enlarge it to review; n cancels."
		if !runnable {
			msg = "Install gopass: the terminal is too small to show the instructions. Enlarge it; esc closes."
		}
		var lines []string
		for _, l := range wrapLines(msg, w) {
			lines = append(lines, st.Dim.Render(l))
		}
		return block(lines, w, h)
	}
	s.inst.offset, s.inst.rows, s.inst.lines = f.offset, f.rows, len(body)
	end := min(f.offset+f.rows, len(body))
	for i := f.offset; i < end; i++ {
		s.inst.seen[i] = true
	}
	switch {
	case !runnable:
	case !f.visibleCmd:
		s.inst.why = "no command is on screen; scroll with j/k or enlarge the terminal"
	case !f.allSeen:
		s.inst.why = "scroll through every command first (j/k, or G for the end)"
	default:
		s.inst.confirmable = true
	}

	lines := []string{st.PaneTitle.Render(fit(title, w))}
	lines = append(lines, pinned...)
	lines = append(lines, body[f.offset:end]...)
	for len(lines) < h-len(footer) {
		lines = append(lines, "")
	}
	for _, l := range footer {
		lines = append(lines, st.Dim.Render(l))
	}
	return block(lines, w, h)
}

// reviewLayout places the window of rows body lines (rows < 1: too small)
// and says what the footer reads.
func (s *secretsScreen) reviewLayout(body []string, isCmd []bool, rows int, runnable bool) reviewFrame {
	f := reviewFrame{rows: rows}
	if rows < 1 {
		return f
	}
	f.offset = clamp(s.inst.offset, 0, max(len(body)-rows, 0)) // after a resize
	end := min(f.offset+rows, len(body))
	f.allSeen = true
	for i := range body {
		inWindow := i >= f.offset && i < end
		if isCmd[i] && inWindow {
			f.visibleCmd = true
		}
		if isCmd[i] && !inWindow && !s.inst.seen[i] {
			f.allSeen = false
		}
	}
	pos := ""
	if len(body) > rows {
		pos = fmt.Sprintf("   lines %d-%d of %d (j/k scroll)", f.offset+1, end, len(body))
	}
	switch {
	case !runnable:
		f.footer = "esc close" + pos
	case !f.visibleCmd:
		f.footer = "n cancel   y does nothing: no command is on screen; scroll with j/k or enlarge the terminal" + pos
	case !f.allSeen:
		f.footer = "n cancel   y works once every command was on screen: scroll to the end (j/k, G)" + pos
	default:
		f.footer = "y install   n cancel (default)" + pos
	}
	return f
}
