package synccmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/spf13/cobra"
)

// Settings of the prompt hook (environment). Both use the reserved ENVMGR_
// prefix, so no profile can set them.
const (
	// EnvHookTimeout is the hook budget, a Go duration (default 5s, clamped
	// to 1s..15s).
	EnvHookTimeout = "ENVMGR_HOOK_TIMEOUT"
	// EnvHookResolve=off makes the hook never resolve: a selected profile with
	// secret references or a config-server source is reported as not applied.
	EnvHookResolve = "ENVMGR_HOOK_RESOLVE"

	// DefaultHookBudget is the hook budget without EnvHookTimeout.
	DefaultHookBudget = 5 * time.Second
	minHookBudget     = time.Second
	maxHookBudget     = 15 * time.Second
)

// Timing of the hook around the budget (variables for tests only).
var (
	// progressDelay: a resolve still running after it prints one line.
	progressDelay = time.Second
	// watchdogGrace: how long after the budget the watchdog fires, for work
	// that ignores its context (a key store, a dead network share).
	watchdogGrace = 500 * time.Millisecond
	// cancelWait: after cancelling, how long the watchdog waits for the work
	// to stop (gopass's process tree to be killed) before giving up.
	cancelWait = 300 * time.Millisecond
	// hookWaitDelay: how long a killed gopass's pipes are still read.
	hookWaitDelay = 500 * time.Millisecond
	// configureSelector lets tests replace resolver parts; nil in production.
	configureSelector func(*selected.Selector)
)

// hookSettings are the parsed hook settings.
type hookSettings struct {
	budget   time.Duration
	resolve  bool
	warnings []string // one line each, for stderr
}

// readHookSettings parses the hook settings. An invalid value warns and
// uses the default; a budget outside 1s..15s warns and is clamped.
func readHookSettings(getenv func(string) string) hookSettings {
	hs := hookSettings{budget: DefaultHookBudget, resolve: true}
	if v := strings.TrimSpace(getenv(EnvHookTimeout)); v != "" {
		d, err := time.ParseDuration(v)
		switch {
		case err != nil || d <= 0:
			hs.warn("%s=%q is not a positive duration such as 5s; using %s", EnvHookTimeout, v, DefaultHookBudget)
		case d < minHookBudget:
			hs.budget = minHookBudget
			hs.warn("%s=%q is below %s; using %s", EnvHookTimeout, v, minHookBudget, minHookBudget)
		case d > maxHookBudget:
			hs.budget = maxHookBudget
			hs.warn("%s=%q is above %s; using %s", EnvHookTimeout, v, maxHookBudget, maxHookBudget)
		default:
			hs.budget = d
		}
	}
	switch v := strings.ToLower(strings.TrimSpace(getenv(EnvHookResolve))); v {
	case "", "on", "1", "true", "yes":
	case "off", "0", "false", "no":
		hs.resolve = false
	default:
		hs.warn("%s=%q is not on or off; using on", EnvHookResolve, v)
	}
	return hs
}

func (hs *hookSettings) warn(format string, a ...any) {
	hs.warnings = append(hs.warnings, "envmgr: warning: "+fmt.Sprintf(format, a...))
}

// runHook is `envmgr sync`: SyncContext runs in a goroutine bounded by the
// hook budget, and this goroutine waits for it, prints the progress line,
// and runs the watchdog, which is the actual guarantee: at budget +
// watchdogGrace it cancels, waits up to cancelWait for the process tree to
// be killed, and gives up whatever the work is doing. Only this goroutine
// writes stdout, and only after a result arrived in time, so a late result
// never prints code. Ctrl-C (and SIGTERM, SIGHUP on Unix) cancels as well.
func runHook(cmd *cobra.Command, kind shell.Kind, s *selected.Selector) error {
	settings := readHookSettings(os.Getenv)
	errw := &guardedWriter{w: cmd.ErrOrStderr()}
	for _, w := range settings.warnings {
		fmt.Fprintln(errw, w)
	}
	s.Warn = errw
	s.Resolver = resolve.ForStore(s.Profiles, errw)
	s.Resolver.WaitDelay = hookWaitDelay
	s.NoResolve = !settings.resolve
	resolving := make(chan string, 1)
	s.OnResolve = func(p profile.Profile) {
		select {
		case resolving <- p.Name:
		default:
		}
	}
	if configureSelector != nil {
		configureSelector(s)
	}

	sigCtx, stopSignals := secrets.WithCancelSignals(context.Background())
	defer stopSignals()
	ctx, cancel := context.WithTimeout(sigCtx, settings.budget)
	defer cancel()
	type outcome struct {
		res selected.Result
		err error
	}
	done := make(chan outcome, 1) // buffered: an abandoned goroutine never blocks
	go func() {
		res, err := s.SyncContext(ctx, kind, shell.OSLookup, false)
		done <- outcome{res, err}
	}()

	watchdog := time.NewTimer(settings.budget + watchdogGrace)
	defer watchdog.Stop()
	var progress <-chan time.Time
	interrupted := sigCtx.Done()
	wasInterrupted := false
	name := ""
	for {
		select {
		case o := <-done:
			errw.Close()
			if o.err != nil {
				return notApplied(kind, o.res.Decision, o.err, settings.budget)
			}
			return report(cmd, s, o.res, false)
		case name = <-resolving:
			resolving = nil
			progress = time.After(progressDelay)
		case <-progress:
			progress = nil
			fmt.Fprintf(errw, "envmgr: reading profile %q for this shell (never prompts, gives up after %s; Ctrl-C skips)\n", name, settings.budget)
		case <-interrupted:
			// The work was cancelled with the signal: give it cancelWait to
			// stop, then the watchdog gives up.
			interrupted, wasInterrupted = nil, true
			watchdog.Reset(cancelWait)
		case <-watchdog.C:
			cancel()
			select {
			case <-done:
			case <-time.After(cancelWait):
			}
			errw.Close()
			if resolving != nil {
				select {
				case name = <-resolving:
				default:
				}
			}
			reason := fmt.Sprintf("gave up after %s: reading it did not finish in time", settings.budget)
			if wasInterrupted {
				reason = "interrupted"
			}
			return notAppliedError(kind, name, reason, "Run: ")
		}
	}
}

// guardedWriter serialises writes to stderr and drops them once closed, so
// a goroutine abandoned by the watchdog cannot write after the final message.
type guardedWriter struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (g *guardedWriter) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return len(p), nil
	}
	return g.w.Write(p)
}

func (g *guardedWriter) Close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}
