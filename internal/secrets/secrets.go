// Package secrets reads the values behind a profile's secret references. It
// only reads: creating, editing and syncing secrets stay with the provider's
// own tool. Values are never stored, cached or logged.
package secrets

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// Mode says whether a provider may ask the user for input.
type Mode int

const (
	// NeverPrompt fails instead of asking (prompt hook, TUI, no terminal).
	// It is the zero value so that forgetting to set a mode is safe.
	NeverPrompt Mode = iota
	// Interactive lets the provider prompt on the terminal.
	Interactive
)

// Options configure one Read (and Missing, Probe, Verify).
type Options struct {
	Mode Mode
	// Env is the environment to start the provider from, as "NAME=value"
	// entries, already cleaned of the active envmgr profile. The executable is
	// looked up in this environment's PATH. nil means empty, not os.Environ.
	Env []string
	// Stdin and Stderr are the terminal, used in Interactive mode only.
	Stdin  *os.File
	Stderr io.Writer
	// BatchLimit lowers the never-prompt budget for the whole call (version
	// check, listing and reads; 15 s in production). 0, a negative value or a
	// value above the production budget keeps the production budget. When it
	// is set, a deadline on the caller's context that comes first is the
	// budget too: running out of either fails with ErrBatchBudget, so a caller
	// can pass the time it has left. Ignored in Interactive mode, which has no
	// budget.
	BatchLimit time.Duration
	// WaitDelay is how long a command's output is still read after gopass
	// exited or was killed (a process it started may hold the pipes); then the
	// pipes are closed. 0 or negative keeps the production default (2 s).
	WaitDelay time.Duration
}

// Provider reads secrets for a batch of references.
type Provider interface {
	// Name is the SecretRef.Provider value this provider serves.
	Name() string
	// Read returns one value per entry of refs, keyed by variable name. It is
	// all or nothing: on error the map is nil. Errors name variables and
	// paths, never values.
	Read(ctx context.Context, refs map[string]profile.SecretRef, opts Options) (map[string]string, error)
}
