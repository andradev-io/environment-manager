package tui

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// requestsScreen is the Requests tab (admin panel phase F): the package
// requests the parent sent to this machine that are still open, of the
// machine's current binding. It only reads the request store
// (pkgrequest.Store.List, which runs no sweep and writes nothing) and the
// binding; it never writes either and never reaches the installer. a hands
// the terminal to `envmgr packages pending approve <id>` and x to `envmgr
// packages pending reject <id>` (the TUI's own executable), which show the
// full review and ask; nothing else here starts a program.
type requestsScreen struct {
	env *env
	// dir is the agent folder (remote.AgentDir) whose store is read.
	dir string

	recs    []pkgrequest.Record // the open requests shown, oldest first
	parent  string              // the parent's label, "" when unknown
	bound   bool                // the machine has a binding
	readErr bool                // the binding or the store could not be read
	cursor  int
	details bool

	status    string
	statusErr bool
}

var (
	_ Screen     = (*requestsScreen)(nil)
	_ Shower     = (*requestsScreen)(nil)
	_ KeyClaimer = (*requestsScreen)(nil)
)

// The hand-off verbs: the subcommands of `envmgr packages pending`.
const (
	verbApprove = "approve"
	verbReject  = "reject"
)

// requestDoneMsg: the hand-off of verb ended with err.
type requestDoneMsg struct {
	verb string
	err  error
}

func newRequestsScreen(e *env, dir string) *requestsScreen {
	s := &requestsScreen{env: e, dir: dir}
	s.load()
	return s
}

// shownRequests returns the records of recs to show at now, oldest first:
// open, of the binding bid, with a valid request id; a planning or awaiting
// record at or past its expiresAt is expired (only a writer's sweep stores
// that) and a running record never expires.
func shownRequests(recs []pkgrequest.Record, bid string, now time.Time) []pkgrequest.Record {
	if bid == "" {
		return nil
	}
	var out []pkgrequest.Record
	for _, r := range recs {
		if r.BindingID != bid || !pkgrequest.ValidRequestID(r.ID) || !pkgrequest.IsOpen(r.State) {
			continue
		}
		if r.State != pkgrequest.StateRunning && !now.Before(r.ExpiresAt) {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ReceivedAt.Before(out[j].ReceivedAt) })
	return out
}

// load reads the binding and the store again. A binding or store that
// cannot be read (damaged, written by a newer envmgr) shows nothing. The
// cursor stays on the same request when it is still shown.
func (s *requestsScreen) load() {
	keep := ""
	if r := s.selected(); r != nil {
		keep = r.ID
	}
	s.recs, s.parent, s.bound, s.readErr = nil, "", false, false
	bid, err := remote.CurrentBindingID(s.dir)
	if err != nil {
		s.readErr = true
		return
	}
	if bid == "" {
		return
	}
	s.bound = true
	all, err := remote.PackagesStore(s.dir).List()
	if err != nil {
		s.readErr = true
		return
	}
	s.recs = shownRequests(all, bid, s.env.clock())
	if b, err := remote.LoadBinding(s.dir); err == nil && pkgrequest.BindingIDOf(b.Credential) == bid {
		s.parent = b.Parent
	}
	s.cursor = 0
	for i, r := range s.recs {
		if r.ID == keep {
			s.cursor = i
		}
	}
	if len(s.recs) == 0 {
		s.details = false
	}
}

// waiting counts the shown requests that await approval (the tab's badge).
func (s *requestsScreen) waiting() int {
	n := 0
	for _, r := range s.recs {
		if r.State == pkgrequest.StateAwaitingApproval {
			n++
		}
	}
	return n
}

func (s *requestsScreen) selected() *pkgrequest.Record {
	if s.cursor < 0 || s.cursor >= len(s.recs) {
		return nil
	}
	return &s.recs[s.cursor]
}

func (s *requestsScreen) Title() string {
	if n := s.waiting(); n > 0 {
		return fmt.Sprintf("Requests (%d)", n)
	}
	return "Requests"
}

func (s *requestsScreen) Capturing() bool { return false }

// ClaimsKey takes esc while the details are open, to close them.
func (s *requestsScreen) ClaimsKey(key string) bool { return s.details && key == "esc" }

func (s *requestsScreen) setStatus(msg string, isErr bool) { s.status, s.statusErr = msg, isErr }

func (s *requestsScreen) Status() (string, bool) {
	if s.status != "" {
		return s.status, s.statusErr
	}
	switch {
	case s.readErr:
		return "the package requests on this machine cannot be read", true
	case len(s.recs) > 0:
		return fmt.Sprintf("%d open package request(s); nothing is installed until you approve one here", len(s.recs)), false
	}
	return "", false
}

// OnShow reads the store again whenever the tab is opened.
func (s *requestsScreen) OnShow() tea.Cmd {
	s.load()
	return nil
}

func (s *requestsScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case requestDoneMsg:
		s.load()
		s.setStatus(endedText(handOffName(msg.verb), msg.err), msg.err != nil)
		return s, nil
	case tea.KeyMsg:
		s.status = ""
		return s, s.updateKey(msg.String())
	}
	return s, nil
}

func (s *requestsScreen) updateKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(s.recs)-1 {
			s.cursor++
		}
	case "enter":
		s.details = !s.details && s.selected() != nil
	case "esc":
		s.details = false
	case "r":
		s.load()
	case "a":
		return s.handOff(verbApprove)
	case "x":
		return s.handOff(verbReject)
	}
	return nil
}

// handOffName is how a hand-off is named in the messages: never with the id.
func handOffName(verb string) string { return "envmgr packages pending " + verb }

// handOff hands the terminal to `<own executable> packages pending <verb>
// <id>` for the selected request. Those commands read the store again, show
// what they will do and ask; the TUI only checks what it can (a request
// awaiting approval for approve; one not yet running for reject).
func (s *requestsScreen) handOff(verb string) tea.Cmd {
	r := s.selected()
	switch {
	case r == nil:
		s.setStatus("no package request is selected", true)
		return nil
	case verb == verbApprove && r.State != pkgrequest.StateAwaitingApproval:
		s.setStatus("only a request awaiting approval can be approved", true)
		return nil
	case verb == verbReject && r.State == pkgrequest.StateRunning:
		s.setStatus("a running request cannot be rejected", true)
		return nil
	case !pkgrequest.ValidRequestID(r.ID):
		s.setStatus("nothing was run: not a package request id", true)
		return nil
	case s.env.executable == "":
		s.setStatus("nothing was run: envmgr cannot tell its own path", true)
		return nil
	}
	name := handOffName(verb)
	intro := "running " + name + ": it shows the full review, with every command, and asks before anything is installed"
	if verb == verbReject {
		intro = "running " + name + ": it asks before it rejects the request"
	}
	cmd := exec.Command(s.env.executable, "packages", "pending", verb, r.ID)
	tc, err := newTerminalCommand(cmd, s.env.terminal, name, intro)
	if err != nil {
		s.setStatus("nothing was run: "+err.Error(), true)
		return nil
	}
	return s.env.exec(tc, func(err error) tea.Msg { return requestDoneMsg{verb: verb, err: err} })
}

func (s *requestsScreen) ShortHelp() []Hint {
	if len(s.recs) == 0 {
		return []Hint{{"r", "reload"}}
	}
	return []Hint{{"a", "review and approve"}, {"x", "reject"}, {"enter", "details"}, {"r", "reload"}}
}

func (s *requestsScreen) FullHelp() []Hint {
	return []Hint{
		{"up/k, down/j", "move"},
		{"enter", "show or hide the request's details"},
		{"esc", "close the details"},
		{"a", "hand the terminal to envmgr packages pending approve <id>: the full review, then it asks"},
		{"x", "hand the terminal to envmgr packages pending reject <id>: it asks first"},
		{"r", "read the requests again"},
	}
}

// stateText is a state as words ("awaiting approval").
func stateText(state string) string { return strings.ReplaceAll(state, "_", " ") }

// specText is what a request asks for.
func specText(sp pkgrequest.Spec) string {
	if len(sp.Groups) > 0 {
		return "groups: " + printable(strings.Join(sp.Groups, ", "))
	}
	return "packages: " + printable(strings.Join(sp.Names, ", "))
}

// clockText is a time of the machine's clock for the list and the details.
func clockText(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func (s *requestsScreen) View(w, h int) string {
	st := s.env.styles
	var lines []string
	from := "the parent"
	if s.parent != "" {
		from = printable(s.parent)
	}
	switch {
	case s.readErr:
		lines = append(lines, st.Error.Render("The package requests on this machine cannot be read; none are shown."))
		return block(lines, w, h)
	case !s.bound:
		lines = append(lines, "This machine is not joined to a parent, so it has no package requests.")
		return block(lines, w, h)
	case len(s.recs) == 0:
		lines = append(lines, "No package request from "+from+" is open on this machine.")
		return block(lines, w, h)
	}
	lines = append(lines, wrapLines("Package requests from "+from+". Nothing is installed until a person approves one here: a opens envmgr packages pending approve, which shows the full review and asks.", w)...)
	lines = append(lines, "")
	lines = append(lines, st.Dim.Render(fmt.Sprintf("  %-8s  %-17s  %-16s  %s", "ID", "STATE", "EXPIRES", "REQUEST")))
	rows := h - len(lines)
	if s.details {
		rows = min(rows, len(s.recs), 5)
	}
	start, end := window(len(s.recs), s.cursor, rows)
	for i := start; i < end; i++ {
		r := s.recs[i]
		expires := clockText(r.ExpiresAt)
		if r.State == pkgrequest.StateRunning {
			expires = "-"
		}
		line := fmt.Sprintf("%-8s  %-17s  %-16s  %s, by %s", r.ID[:8], stateText(r.State), expires, specText(r.Spec), printable(r.RequestedBy))
		if i == s.cursor {
			lines = append(lines, st.Selected.Render("> "+line))
		} else {
			lines = append(lines, "  "+line)
		}
	}
	if s.details {
		if r := s.selected(); r != nil {
			lines = append(lines, "")
			lines = append(lines, s.detailLines(*r, w)...)
		}
	}
	return block(lines, w, h)
}

// detailLines are the selected request's details: what it asks for, who
// asked, its times and the summary of the plan this machine computed. The
// store holds no command line: the full review is shown by pending approve.
func (s *requestsScreen) detailLines(r pkgrequest.Record, w int) []string {
	st := s.env.styles
	out := []string{
		st.PaneTitle.Render("Request " + r.ID),
		"State:        " + stateText(r.State),
		"Asks for:     " + specText(r.Spec),
		"Requested by: " + printable(r.RequestedBy),
		"Received:     " + clockText(r.ReceivedAt),
	}
	if r.State != pkgrequest.StateRunning {
		out = append(out, "Expires:      "+clockText(r.ExpiresAt))
	}
	if p := r.Plan; p != nil {
		var steps []string
		steps = append(steps, fmt.Sprintf("%d install step(s)", p.Steps.Install))
		if p.Steps.SudoValidate || p.Steps.SudoDrop {
			steps = append(steps, "sudo")
		}
		if p.Steps.Refresh {
			steps = append(steps, "a package list refresh")
		}
		out = append(out, "Plan:         "+strings.Join(steps, ", "))
		for _, it := range p.Items {
			src := ""
			if it.Manager != "" {
				src = " via " + printable(it.Manager) + " " + printable(it.ID)
				if it.Bucket != "" {
					src += " (bucket " + printable(it.Bucket) + ")"
				}
			}
			if it.Sudo {
				src += ", through sudo"
			}
			out = append(out, "  "+printable(it.Name)+": "+stateText(printable(it.Status))+src)
		}
	} else if r.State == pkgrequest.StatePlanning {
		out = append(out, "Plan:         this machine is still computing it")
	}
	out = append(out, wrapLines("The full review, with every command, is shown by envmgr packages pending approve before it asks.", w)...)
	return out
}
