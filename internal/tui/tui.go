// Package tui is envmgr's terminal UI (Bubble Tea).
//
// A child process cannot change its parent shell, so the TUI draws on stderr
// and, when the user activates or deactivates a profile, ends the program
// with Result.Code: the same shell code "envmgr use" / "envmgr deactivate"
// print, which the caller writes to stdout for the shell to evaluate
// (eval "$(envmgr tui)", envmgr tui --shell powershell | Invoke-Expression).
// When stdout is a terminal (nothing would evaluate the code) the TUI shows
// how to wrap the command instead of exiting with code.
//
// The App is a frame (header, tabs, status, help bar, help overlay) around a
// list of Screen values: Profiles, Secrets and, when Options.AgentDir names
// the agent folder, Requests (package requests from a parent, phase F).
package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Minimum size for the full two-pane layout; smaller terminals get one pane.
const (
	MinWidth  = 60
	MinHeight = 15

	// below this the TUI only shows a "too small" message.
	tinyWidth  = 24
	tinyHeight = 6
)

// Action is what the user chose when the program ended with output.
type Action string

const (
	ActionNone       Action = ""
	ActionActivate   Action = "activate"
	ActionDeactivate Action = "deactivate"
)

// Result is the outcome of a run. Code is empty unless the user activated or
// deactivated a profile; it is the only thing the command writes to stdout.
type Result struct {
	Action  Action
	Profile string
	Code    string
	// Message is a one-line confirmation for stderr (after the TUI closed).
	Message string
}

// Options configures the TUI.
type Options struct {
	Store *profile.Store
	// Shell is the syntax of the code produced on activate/deactivate.
	Shell shell.Kind
	// ShellError, when set, says why the user's shell can run no activation
	// code: the TUI then refuses to activate or deactivate.
	ShellError error
	// Lookup reads the calling shell's environment (shell.OSLookup).
	Lookup shell.LookupFunc
	// StdoutIsTerminal: stdout is not captured, so the TUI must not exit with
	// shell code; it shows how to wrap the command instead.
	StdoutIsTerminal bool
	// Copy puts text on the clipboard (nil: copying is unavailable).
	Copy func(string) error
	// Styles; zero value means plain (no colors), as used by tests.
	Styles *Styles
	// Command is how the user invokes envmgr in one-liners (default "envmgr").
	Command string
	// HostsFile is the hosts file a profile's hosts are applied to (default:
	// hosts.ResolvePath, i.e. $ENVMGR_HOSTS_FILE or the system file).
	HostsFile string
	// Secrets reads secret references on activation, never prompting (nil:
	// gopass).
	Secrets secrets.Provider
	// Tick schedules a redraw message (tea.Tick in production). It drives the
	// elapsed time shown while an activation runs; nil: no ticks (tests, where
	// commands run synchronously).
	Tick func(time.Duration, func(time.Time) tea.Msg) tea.Cmd
	// KeyLookup finds the config-server API key of a profile's source; nil
	// means the resolver's default. It gets the activation's context, which is
	// cancelled by esc, ctrl+c and Shutdown. See KeyLookup.
	KeyLookup KeyLookup
	// Checker checks gopass and its store for the Secrets tab and the
	// reference form (status, listing, test reads); nil: the real gopass.
	// Tests pass a fake.
	Checker secretcheck.Gopass
	// Environ is the environment gopass is looked up and run in (nil:
	// os.Environ()). The active profile is always undone first
	// (shell.CleanEnviron), so a profile never chooses the gopass or store.
	Environ []string
	// Terminal is the terminal (envmgr's stderr) a program handed the screen
	// gets as its stdout and stderr: "gopass setup" and "gopass clone" from
	// the Secrets tab. nil: such programs cannot be run from the TUI. It must
	// never be envmgr's stdout, which the shell evaluates.
	Terminal *os.File
	// Installer installs gopass. Declared for phase 5; nothing uses it yet
	// (no key offers an install while it is nil).
	Installer secretcheck.Installer
	// AgentDir is the agent folder (remote.AgentDir) whose package request
	// store the Requests tab reads, read-only. "": no Requests tab.
	AgentDir string
	// Executable is envmgr's own executable, which the Requests tab hands
	// the terminal to (`packages pending approve|reject <id>`); "":
	// os.Executable().
	Executable string
	// Now is the clock the Requests tab tells expired requests by (nil:
	// time.Now).
	Now func() time.Time
}

// KeyLookup finds the API key for app/env on a config server (key, where it
// came from, error). It must return soon after ctx ends; the TUI cancels ctx
// when the user cancels an activation or quits.
//
// It has the same signature as configsrc.FindKeyContext, which the resolver
// uses when no KeyLookup is set; see resolverFor.
type KeyLookup func(ctx context.Context, server, app, env string) (key, from string, err error)

// env is what every screen shares.
type env struct {
	store       *profile.Store
	kind        shell.Kind
	shellErr    error
	lookup      shell.LookupFunc
	stdoutTTY   bool
	copy        func(string) error
	styles      Styles
	command     string
	hostsFile   string
	secrets     secrets.Provider
	tick        func(time.Duration, func(time.Time) tea.Msg) tea.Cmd
	keyLookup   KeyLookup
	jobs        *jobs
	activeName  string
	activeState shell.State
	// checker is where gopass comes from for checks (secretcheck cleans the
	// environment itself).
	checker   secretcheck.Env
	terminal  *os.File
	installer secretcheck.Installer // phase 5; unused
	// escHeld: esc just cancelled running work (holdEsc). Until another key
	// is pressed, esc does not quit, so pressing esc repeatedly to cancel
	// never leaves the TUI.
	escHeld bool
	// frame counts what the App drew: View adds one per frame, and a resize
	// adds one (its frame is not drawn yet). A screen that records the frame
	// it last drew can tell whether that drawing is what is on screen now
	// (the Secrets tab's install confirmation).
	frame uint64
	// exec hands the terminal to a program (tea.Exec; tests capture it).
	exec func(tea.ExecCommand, tea.ExecCallback) tea.Cmd
	// executable is envmgr's own path (the Requests tab's hand-offs).
	executable string
	// now is the Requests tab's clock.
	now func() time.Time
}

// clock is the time now on the env's clock.
func (e *env) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// holdEsc makes the next esc presses (until another key) not quit; call it
// when esc cancelled running work.
func (e *env) holdEsc() { e.escHeld = true }

// gopass is the checker's gopass (the real one when none was given).
func (e *env) gopass() secretcheck.Gopass {
	if e.checker.Gopass != nil {
		return e.checker.Gopass
	}
	return secrets.NewGopass()
}

// cleanEnviron is the environment gopass runs in: the given one (or the
// process's) with the active profile undone, as secretcheck does it.
func (e *env) cleanEnviron() []string {
	environ := e.checker.Environ
	if environ == nil {
		environ = os.Environ()
	}
	return shell.CleanEnviron(environ)
}

// App is the root Bubble Tea model.
type App struct {
	env      *env
	screens  []Screen
	active   int
	width    int
	height   int
	showHelp bool
	result   Result
	done     bool
}

// New builds the TUI model. It reads the store synchronously so the first
// frame (and tests) see the profiles immediately.
func New(o Options) *App {
	e := &env{
		store:      o.Store,
		kind:       o.Shell,
		lookup:     o.Lookup,
		stdoutTTY:  o.StdoutIsTerminal,
		copy:       o.Copy,
		command:    o.Command,
		hostsFile:  o.HostsFile,
		secrets:    o.Secrets,
		tick:       o.Tick,
		keyLookup:  o.KeyLookup,
		jobs:       newJobs(),
		checker:    secretcheck.Env{Gopass: o.Checker, Environ: o.Environ},
		terminal:   o.Terminal,
		installer:  o.Installer,
		exec:       tea.Exec,
		executable: o.Executable,
		now:        o.Now,
	}
	if e.executable == "" {
		e.executable, _ = os.Executable()
	}
	if e.hostsFile == "" {
		e.hostsFile, _ = hosts.ResolvePath("")
	}
	e.shellErr = o.ShellError
	if e.kind == "" {
		kind, err := shell.Detect()
		if err != nil {
			kind, e.shellErr = shell.Bash, err
		}
		e.kind = kind
	}
	if e.lookup == nil {
		e.lookup = shell.OSLookup
	}
	if e.command == "" {
		e.command = "envmgr"
	}
	if o.Styles != nil {
		e.styles = *o.Styles
	} else {
		e.styles = NewStyles(nil)
	}
	e.activeState = shell.ReadState(e.lookup)
	e.activeName = e.activeState.Profile
	screens := []Screen{newProfilesScreen(e), newSecretsScreen(e)}
	if o.AgentDir != "" {
		screens = append(screens, newRequestsScreen(e, o.AgentDir))
	}
	return &App{
		env: e,
		// Extension point: append further screens (remotes, parents) here.
		screens: screens,
	}
}

// Result returns the outcome once the program has ended.
func (a *App) Result() Result { return a.result }

// Shutdown cancels every running operation (secret reads, config-server
// fetches, key lookups) and waits up to timeout until each has returned, so
// no gopass started by the TUI outlives it. Call it after the program ended,
// on every exit path (quit, error, cancelled context, signal); it is safe to
// call more than once. The error says that some did not stop in time.
func (a *App) Shutdown(timeout time.Duration) error { return a.env.jobs.shutdown(timeout) }

// Init implements tea.Model.
func (a *App) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if a.done {
		// The program is ending: no late result (a read that finished after
		// ctrl+c, say) may produce code or change the result.
		return a, nil
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.env.frame++ // what was drawn before is not what the new size shows
		return a, nil
	case ExitMsg:
		a.env.jobs.cancelAll() // only stale (cancelled) work can still run
		a.result = msg.Result
		a.done = true
		return a, tea.Quit
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC {
			return a.quit()
		}
		escHeld := a.env.escHeld
		if msg.String() != "esc" {
			a.env.escHeld = false
		}
		if a.showHelp {
			a.showHelp = false
			return a, nil
		}
		claimed := false
		if kc, ok := a.screens[a.active].(KeyClaimer); ok {
			claimed = kc.ClaimsKey(msg.String())
		}
		if !a.screens[a.active].Capturing() && !claimed {
			switch msg.String() {
			case "esc":
				if escHeld {
					return a, nil // esc just cancelled something: stay
				}
				return a.quit()
			case "q":
				return a.quit()
			case "?":
				a.showHelp = true
				return a, nil
			case "tab":
				return a, a.show((a.active + 1) % len(a.screens))
			case "shift+tab":
				return a, a.show((a.active + len(a.screens) - 1) % len(a.screens))
			}
		}
		s, cmd := a.screens[a.active].Update(msg)
		a.screens[a.active] = s
		return a, cmd
	}
	// Every other message (results of asynchronous work, ticks) goes to all
	// screens, so a result is not lost after a tab switch; each screen ignores
	// messages that are not its own.
	var cmds []tea.Cmd
	for i, scr := range a.screens {
		s, cmd := scr.Update(msg)
		a.screens[i] = s
		cmds = append(cmds, cmd)
	}
	return a, tea.Batch(cmds...)
}

// show makes screen i the active one and tells it (Shower).
func (a *App) show(i int) tea.Cmd {
	a.active = i
	if sh, ok := a.screens[i].(Shower); ok {
		return sh.OnShow()
	}
	return nil
}

// quit ends the program without output. Running work is cancelled at once;
// Shutdown waits for it.
func (a *App) quit() (tea.Model, tea.Cmd) {
	a.env.jobs.cancelAll()
	a.result = Result{}
	a.done = true
	return a, tea.Quit
}

func (a *App) size() (int, int) {
	w, h := a.width, a.height
	if w <= 0 {
		w = 80
	}
	if h <= 0 {
		h = 24
	}
	return w, h
}

// View implements tea.Model.
func (a *App) View() string {
	if a.done {
		return ""
	}
	a.env.frame++
	st := a.env.styles
	w, h := a.size()
	if w < tinyWidth || h < tinyHeight {
		return block(wrapLines(fmt.Sprintf("envmgr: terminal too small (%dx%d). Enlarge it or press q.", w, h), w), w, h)
	}
	scr := a.screens[a.active]

	// The body first: a screen may decide while drawing what its keys do now
	// (the install confirmation), and the status and help bar then say so.
	bodyH := h - 3
	var body string
	if a.showHelp {
		body = a.helpOverlay(scr, w, bodyH)
	} else {
		body = scr.View(w, bodyH)
	}
	header := a.header(w)
	statusText, isErr := scr.Status()
	statusStyle := st.Dim
	if isErr {
		statusStyle = st.Error
	}
	status := pad(statusStyle.Render(fit(statusText, w)), w)
	helpBar := a.helpBar(scr, w)
	return strings.Join([]string{header, body, status, helpBar}, "\n")
}

func (a *App) header(w int) string {
	st := a.env.styles
	left := st.Title.Render("envmgr")
	for i, s := range a.screens {
		if i == a.active {
			left += "  " + st.TabActive.Render(s.Title())
		} else {
			left += "  " + st.TabInactive.Render(s.Title())
		}
	}
	active := a.env.activeName
	if active == "" {
		active = "none"
	}
	shellName := string(a.env.kind)
	if a.env.shellErr != nil {
		shellName = "unsupported"
	}
	right := st.HeaderInfo.Render(fmt.Sprintf("active: %s  shell: %s", active, shellName))
	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		return pad(left, w)
	}
	return left + strings.Repeat(" ", gap) + right
}

func (a *App) helpBar(scr Screen, w int) string {
	st := a.env.styles
	render := func(h Hint) string { return st.HelpKey.Render(h.Key) + " " + st.HelpDesc.Render(h.Desc) }
	// "? help  q quit" always stays visible; screen hints that do not fit
	// are dropped whole (the ? overlay lists everything).
	suffix := ""
	if !scr.Capturing() {
		suffix = render(Hint{"?", "help"}) + "  " + render(Hint{"q", "quit"})
	}
	room := w - lipgloss.Width(suffix)
	if suffix != "" {
		room -= 2
	}
	line := ""
	for _, h := range scr.ShortHelp() {
		part := render(h)
		if line != "" {
			part = "  " + part
		}
		if lipgloss.Width(line)+lipgloss.Width(part) > room {
			break
		}
		line += part
	}
	if suffix != "" {
		if line != "" {
			line += "  "
		}
		line += suffix
	}
	return pad(line, w)
}

// activationHelp explains, in the help overlay, how activation reaches the
// shell.
func (a *App) activationHelp() string {
	if a.env.shellErr != nil {
		return "Activation is off: " + a.env.shellErr.Error() + ". Keys q, esc and ctrl+c quit without printing anything."
	}
	return fmt.Sprintf("Activation: a program cannot change its parent shell, so the TUI draws on stderr and prints the activation code on stdout when it exits. Start it as: %s to let activate/deactivate change this shell. Keys q, esc and ctrl+c quit without printing anything.",
		WrapCommand(a.env.kind, a.env.command+" tui --shell "+string(a.env.kind)))
}

func (a *App) helpOverlay(scr Screen, w, h int) string {
	st := a.env.styles
	lines := wrapLines(a.activationHelp(), w)
	lines = append(lines, "", st.PaneTitle.Render("Keys")+st.Dim.Render("  (any key closes)"))
	all := append(scr.FullHelp(),
		Hint{"tab / shift+tab", "next / previous tab"},
		Hint{"?", "toggle this help"},
		Hint{"q, esc, ctrl+c", "quit without output"},
	)
	kw := 0
	for _, hn := range all {
		if l := lipgloss.Width(hn.Key); l > kw {
			kw = l
		}
	}
	for _, hn := range all {
		lines = append(lines, "  "+st.HelpKey.Render(pad(hn.Key, kw))+"  "+st.HelpDesc.Render(hn.Desc))
	}
	return block(lines, w, h)
}

// WrapCommand returns the one-liner that makes shell k evaluate the stdout
// of cmdline (which must already contain --shell when needed).
func WrapCommand(k shell.Kind, cmdline string) string { return shell.EvalCommand(k, cmdline) }
