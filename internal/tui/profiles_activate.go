package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// secretsBudget is the never-prompt time budget of one batch of secret reads,
// shown while an activation runs. It mirrors defaultNeverPromptBatchLimit in
// internal/secrets (not exported); keep them equal.
const secretsBudget = 15 * time.Second

// activation is an activation in progress: a profile with secret references
// or a config-server source is resolved in a tea.Cmd, so the screen keeps
// drawing and handling keys, and esc can cancel it. The resolved profile is
// never kept here.
type activation struct {
	job     *job
	name    string
	refs    int  // number of secret references
	source  bool // has a config-server source
	both    bool // scope "both": apply the hosts after a successful read
	started time.Time
}

// activationDoneMsg is the result of an activation's work function. resolved
// holds secret values: never format, log or keep it. String and GoString
// redact it, so a %v or %#v (a test failure, a debug print) cannot show it.
type activationDoneMsg struct {
	gen      uint64
	resolved profile.Profile
	err      error
	warnings string // resolver notices (stale cache, skipped keys); no values
}

func (m activationDoneMsg) String() string {
	return fmt.Sprintf("activationDoneMsg{gen: %d, values: redacted}", m.gen)
}

func (m activationDoneMsg) GoString() string { return m.String() }

// activationTickMsg redraws the elapsed time of activation gen.
type activationTickMsg struct{ gen uint64 }

// needsResolve reports whether activating p reads secrets or contacts a
// config server; only those activations run asynchronously.
func needsResolve(p profile.Profile) bool { return p.Source != nil || p.HasSecrets() }

// startActivation resolves p in a command and shows the progress box. Every
// key but esc (cancel) and ctrl+c (quit, handled by the App) is ignored
// until the result arrives, so a second enter starts nothing.
func (s *profilesScreen) startActivation(p profile.Profile, both bool) tea.Cmd {
	resolver := s.env.resolverFor
	jb, work := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		var warn strings.Builder
		r := resolver(ctx)
		r.Warn = &warn
		resolved, err := r.Resolve(ctx, p)
		return activationDoneMsg{gen: gen, resolved: resolved, err: err, warnings: warn.String()}
	})
	s.act = &activation{job: jb, name: p.Name, refs: len(p.Secrets), source: p.Source != nil, both: both, started: jb.started}
	s.mode = modeActivating
	s.setStatus("", false)
	return tea.Batch(work, s.tickCmd(jb.gen))
}

// resolverFor builds the resolver of one activation; only that activation's
// work goroutine uses it. Secrets are read without prompting (the zero Mode):
// the TUI owns the terminal, and a pinentry-curses prompt would fight it.
//
// WP B plugs in here. With Options.KeyLookup set, the lookup gets ctx, so
// cancelling stops it. Otherwise the resolver's default lookup is used: today
// configsrc.FindKey, which takes no context, so on a hung OS key store esc
// and Shutdown can only abandon the goroutine. B makes the default
// context-aware (configsrc.FindKeyContext) and has Resolve honour ctx during
// the lookup; if B changes the type of Resolver.Key (for example to take a
// context), only the adapter below changes.
func (e *env) resolverFor(ctx context.Context) *resolve.Resolver {
	r := resolve.ForStore(e.store, nil)
	r.Secrets = e.secrets
	if lookup := e.keyLookup; lookup != nil {
		r.Key = func(server, app, stage string) (string, string, error) {
			return lookup(ctx, server, app, stage)
		}
	}
	return r
}

func (s *profilesScreen) tickCmd(gen uint64) tea.Cmd {
	if s.env.tick == nil {
		return nil
	}
	return s.env.tick(time.Second, func(time.Time) tea.Msg { return activationTickMsg{gen: gen} })
}

// updateActivating handles keys while an activation runs: esc cancels it,
// everything else is ignored.
func (s *profilesScreen) updateActivating(km tea.KeyMsg) tea.Cmd {
	if km.String() != "esc" || s.act == nil {
		return nil
	}
	name := s.act.name
	s.env.jobs.cancel(s.act.job)
	s.env.holdEsc() // a second esc (pressed to be sure) must not quit
	s.act = nil
	s.mode = modeNormal
	s.setStatus(fmt.Sprintf("activation of %q cancelled; nothing was changed", name), false)
	return nil
}

// updateActivationTick keeps the elapsed time moving while gen runs.
func (s *profilesScreen) updateActivationTick(msg activationTickMsg) tea.Cmd {
	if s.act == nil || s.act.job.gen != msg.gen {
		return nil
	}
	return s.tickCmd(msg.gen)
}

// finishActivation takes the result of the running activation. A result of
// cancelled work (another generation, or none running) is dropped.
func (s *profilesScreen) finishActivation(msg activationDoneMsg) tea.Cmd {
	act := s.act
	if act == nil || act.job.gen != msg.gen {
		return nil
	}
	s.act = nil
	s.mode = modeNormal
	var secretsErr *resolve.SecretsError
	switch {
	case errors.As(msg.err, &secretsErr):
		s.showSecretsError(act.name, secretsErr, msg.warnings)
		return nil
	case msg.err != nil:
		s.setStatus(printable(msg.err.Error()), true)
		return nil
	}
	return s.finish(act.name, msg.resolved, act.both, msg.warnings)
}

// finish renders the activation code of resolved and ends the program with
// it. With both, the hosts are applied first; when that fails nothing is
// printed and the TUI stays open, so the shell is never left half applied.
// warnings go to stderr before the confirmation.
func (s *profilesScreen) finish(name string, resolved profile.Profile, both bool, warnings string) tea.Cmd {
	code, err := shell.Use(s.env.kind, s.env.lookup, resolved)
	if err != nil {
		s.setStatus(fmt.Sprintf("profile %q: %v", name, err), true)
		return nil
	}
	msg := fmt.Sprintf("envmgr: activated profile %q (%d variables)", name, len(resolved.Vars))
	if both {
		if !s.applyHosts(name) {
			return nil
		}
		msg += "; " + s.status
	}
	if w := strings.TrimRight(warnings, "\n"); w != "" {
		msg = w + "\n" + msg
	}
	return exitCmd(Result{Action: ActionActivate, Profile: name, Code: code, Message: msg})
}

// activatingView is the progress box. When the box does not fit, plain lines
// are drawn, and the middle lines are dropped first so "esc cancel" stays.
func (s *profilesScreen) activatingView(w, h int) string {
	st := s.env.styles
	act := s.act
	if act == nil {
		return block(nil, w, h)
	}
	title := st.PaneTitle.Render("Activating " + act.name)
	var middle []string
	if act.source {
		middle = append(middle, "Fetching variables from the config server")
	}
	if act.refs > 0 {
		noun := "references"
		if act.refs == 1 {
			noun = "reference"
		}
		middle = append(middle, fmt.Sprintf("Reading %d secret %s (never prompts)", act.refs, noun))
	}
	elapsed := fmt.Sprintf("%ds", int(time.Since(act.started).Seconds()))
	if act.refs > 0 {
		elapsed += fmt.Sprintf(" (secrets give up after %s)", secretsBudget)
	}
	footer := st.Dim.Render("esc cancel")

	iw := w - 4 // border + padding, as in noticeView
	if iw >= 10 {
		lines := append(append([]string{title}, middle...), elapsed, "", footer)
		box := st.Notice.Width(iw + 2).Render(strings.Join(lines, "\n"))
		if lipgloss.Height(box) <= h && lipgloss.Width(box) <= w {
			return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, box)
		}
	}

	// Plain lines. Drop the middle lines (last first), then the elapsed time,
	// then the title, until the rest fits; the footer always stays.
	parts := [][]string{wrapLines(title, w)}
	for _, m := range middle {
		parts = append(parts, wrapLines(m, w))
	}
	parts = append(parts, wrapLines(elapsed, w))
	keep := make([]bool, len(parts))
	for i := range keep {
		keep[i] = true
	}
	count := func() int {
		n := 1 // footer
		for i, p := range parts {
			if keep[i] {
				n += len(p)
			}
		}
		return n
	}
	order := make([]int, 0, len(parts))
	for i := len(parts) - 2; i >= 1; i-- { // middle lines, last first
		order = append(order, i)
	}
	order = append(order, len(parts)-1, 0) // then elapsed, then title
	for _, i := range order {
		if count() <= h {
			break
		}
		keep[i] = false
	}
	var lines []string
	for i, p := range parts {
		if keep[i] {
			lines = append(lines, p...)
		}
	}
	if len(lines) > h-1 {
		lines = lines[:max(h-1, 0)]
	}
	lines = append(lines, fit(footer, w))
	return block(lines, w, h)
}
