// Package mcpview holds the read-only data the MCP server returns.
//
// Rules (see .claude/plans/mcp-server.md, section 3):
//   - every output type is a hand-written allow-list DTO: no value, no secret
//     reference path, no API key, no raw profile.Profile or InventoryResult;
//   - text that came from outside envmgr's own code (servers, manifests, other
//     machines) goes only under an `Untrusted` field, through Escape;
//   - this package imports no MCP SDK and no writer or install package (a test
//     checks the import graph).
package mcpview

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// Limits shared by every tool.
const (
	DefaultLimit   = 100
	MaxLimit       = 500
	MaxTextRunes   = 256   // one untrusted string
	MaxResultBytes = 65536 // one tool result
)

// Error codes of a ToolError.
const (
	CodeNotFound        = "not_found"
	CodeInvalidArgument = "invalid_argument"
	CodeUnavailable     = "unavailable"
	CodeTimeout         = "timeout"
	CodeGrantRequired   = "grant_required"
	CodeInternal        = "internal"
)

// ToolError is the only error a collector returns. Message is written by
// envmgr, never copied from outside text; anything from outside goes through
// Escape first.
type ToolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *ToolError) Error() string { return e.Code + ": " + e.Message }

// Err builds a ToolError.
func Err(code, msg string) *ToolError { return &ToolError{Code: code, Message: msg} }

// ConfigCache is what config_status needs from the offline cache: when it was
// fetched, its age and how many variables it holds. It never returns names or
// values. configsrc.Cache satisfies it.
type ConfigCache interface {
	Stat(server, app, env string, now time.Time) (exists bool, fetchedAt time.Time, age time.Duration, varCount int)
}

// Env is everything a collector may use. Collectors must not read the process
// environment for state ("current profile") or touch the network.
type Env struct {
	Store       *profile.Store
	Selected    *selected.Selector
	Home        string // envmgr home directory (ENVMGR_HOME or default)
	HostsPath   string // hosts file to read; "" = the OS default
	ConfigCache ConfigCache
	Grants      map[string]bool // "gopass", "hub", ...; nil = none
	Now         func() time.Time
}

// Granted reports whether an opt-in grant is on.
func (e Env) Granted(name string) bool { return e.Grants[name] }

// Clock returns Now or time.Now.
func (e Env) Clock() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Escape makes text from outside safe to return: control, format (including
// bidi and zero-width) characters and ANSI escapes are dropped, whitespace is
// collapsed, and the result is cut to max runes (MaxTextRunes when max <= 0).
func Escape(s string, max int) string {
	if max <= 0 {
		max = MaxTextRunes
	}
	var b strings.Builder
	n := 0
	space := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == 0x1b { // drop an ANSI CSI sequence
			if i < len(s) && s[i] == '[' {
				i++
				for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
			}
			continue
		}
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		need := 1
		if space && n > 0 {
			need = 2
		}
		if n+need > max {
			break
		}
		if need == 2 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
		n += need
	}
	return b.String()
}

// Page applies limit and an opaque offset cursor to a sorted list of length n.
// It returns the start and end indexes and the next cursor ("" at the end).
// A bad cursor or limit gives an invalid_argument ToolError.
func Page(n, limit int, cursor string) (start, end int, next string, err *ToolError) {
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 0 || limit > MaxLimit {
		return 0, 0, "", Err(CodeInvalidArgument, "limit must be between 1 and 500")
	}
	if cursor != "" {
		off, ok := decodeCursor(cursor)
		if !ok || off > n {
			return 0, 0, "", Err(CodeInvalidArgument, "bad cursor")
		}
		start = off
	}
	end = start + limit
	if end >= n {
		return start, n, "", nil
	}
	return start, end, encodeCursor(end), nil
}

// ctxErr maps a finished context to a ToolError (nil when still live).
func ctxErr(ctx context.Context) *ToolError {
	if ctx.Err() == nil {
		return nil
	}
	return Err(CodeTimeout, "the call took too long or was cancelled")
}
