// Package secrets reads the values behind a profile's secret references. It
// only reads: creating, editing and syncing secrets stay with the provider's
// own tool. Values are never stored, cached or logged.
package secrets

import (
	"context"
	"io"
	"os"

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

// Options configure one Read.
type Options struct {
	Mode Mode
	// Env is the environment to start the provider from, as "NAME=value"
	// entries, already cleaned of the active envmgr profile. The executable is
	// looked up in this environment's PATH. nil means empty, not os.Environ.
	Env []string
	// Stdin and Stderr are the terminal, used in Interactive mode only.
	Stdin  *os.File
	Stderr io.Writer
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
