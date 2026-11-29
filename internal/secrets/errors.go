package secrets

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// Causes of a failed Read or Missing. Test them with errors.Is; use errors.As
// with *Error or *RefError for the details.
var (
	// ErrNotInstalled: no gopass executable in the PATH of Options.Env.
	ErrNotInstalled = errors.New("gopass was not found in PATH")
	// ErrVersion: gopass is older than 1.17.0, or its version could not be read.
	ErrVersion = errors.New("gopass is too old or its version could not be read")
	// ErrNoStore: gopass has no password store (gopass exit code 6).
	ErrNoStore = errors.New("gopass has no password store")
	// ErrPathNotFound: the path is not a secret in `gopass ls --flat` (or the
	// entry disappeared between the listing and the read).
	ErrPathNotFound = errors.New("gopass has no secret at this path")
	// ErrReadFailed: gopass did not succeed (could not decrypt, store locked,
	// missing field, any non-zero exit), or a listing failed. ErrDecrypt,
	// ErrFieldNotFound and ErrNoPassword are more precise kinds of it.
	ErrReadFailed = errors.New("gopass could not read the secret")
	// ErrTimeout: one gopass command ran past its time limit and was killed.
	ErrTimeout = errors.New("gopass did not answer in time")
	// ErrBatchBudget: in NeverPrompt mode, the whole batch ran past its budget.
	ErrBatchBudget = errors.New("reading the secrets took longer than the never-prompt time budget")
	// ErrUnusableValue: the value cannot be a variable value (NUL byte, a
	// newline in a password read, too large).
	ErrUnusableValue = errors.New("the secret cannot be used as a variable value")
	// ErrInvalidReference: the reference failed validation or names another
	// provider. Nothing was run.
	ErrInvalidReference = errors.New("the secret reference is invalid")
	// ErrStartFailed: gopass could not be started or put under process control.
	ErrStartFailed = errors.New("gopass could not be started")

	// Kinds of ErrReadFailed told from what a failed `gopass show` printed;
	// errors.Is(err, ErrReadFailed) is true for each.

	// ErrDecrypt: gopass could not decrypt the entry (locked key, passphrase
	// needed, not a recipient).
	ErrDecrypt error = readFailure("gopass could not decrypt the secret")
	// ErrFieldNotFound: the entry has no such field.
	ErrFieldNotFound error = readFailure("the entry has no such field")
	// ErrNoPassword: the entry has no password (its first line is empty).
	ErrNoPassword error = readFailure("the entry has no password")
)

// readFailure is a more precise ErrReadFailed.
type readFailure string

func (e readFailure) Error() string { return string(e) }

func (e readFailure) Is(target error) bool { return target == ErrReadFailed }

// PromptMayHelp reports whether err is a never-prompt failure that the same
// read in a terminal, where gopass may ask for a passphrase, could fix (a
// locked key, an unknown read failure, the never-prompt time budget). The
// provider names no command: callers add the one that fits.
func PromptMayHelp(err error) bool {
	var refErr *RefError
	if errors.As(err, &refErr) {
		return refErr.promptMayHelp
	}
	var batchErr *Error
	return errors.As(err, &batchErr) && batchErr.promptMayHelp
}

// Error is a failure not tied to one reference (gopass missing, version,
// store, listing, time), or several references failing together (Refs).
// Cause is one of the Err* values or a context error. Detail is a short text
// for humans; it never holds a secret value or gopass stdout.
type Error struct {
	Cause  error
	Detail string
	// Refs are the failing references when several fail at once (paths
	// missing from the store), in variable-name order.
	Refs          []*RefError
	msg           string
	promptMayHelp bool
}

func (e *Error) Error() string {
	if e.msg == "" && e.Cause != nil {
		return e.Cause.Error()
	}
	return e.msg
}

func (e *Error) Unwrap() error { return e.Cause }

// RefError is a failure of one reference: Var is the variable name, Ref the
// reference. Cause is one of the Err* values or a context error.
type RefError struct {
	Var           string
	Ref           profile.SecretRef
	Cause         error
	Detail        string
	msg           string
	promptMayHelp bool
}

func (e *RefError) Error() string {
	if e.msg == "" && e.Cause != nil {
		return refPrefix(e.Var, e.Ref) + e.Cause.Error()
	}
	return e.msg
}

func (e *RefError) Unwrap() error { return e.Cause }

// forVar returns a copy of e that names the variable name instead of e.Var
// (the same reference read once for several variables).
func (e *RefError) forVar(name string) *RefError {
	c := *e
	c.Var = name
	if e.msg != "" {
		c.msg = refPrefix(name, e.Ref) + strings.TrimPrefix(e.msg, refPrefix(e.Var, e.Ref))
	}
	return &c
}

func newError(cause error, detail, hint string) *Error {
	return &Error{Cause: cause, Detail: detail, msg: compose(cause.Error(), detail, hint)}
}

func newRefError(name string, ref profile.SecretRef, cause error, detail, hint string) *RefError {
	return &RefError{Var: name, Ref: ref, Cause: cause, Detail: detail, msg: refPrefix(name, ref) + compose(cause.Error(), detail, hint)}
}

func refPrefix(name string, ref profile.SecretRef) string {
	return describeRef(name, ref) + ": "
}

// describeRef is "NAME (gopass path [field f])" with every character that is
// not printable escaped (escapeText): a name or path may come from any caller
// (a TUI form, a synced store) and must not drive the terminal.
func describeRef(name string, ref profile.SecretRef) string {
	return escapeText(name) + " (" + escapeText(ref.Describe()) + ")"
}

// escapeText returns s with control, format, separator and other non-printable
// characters (all but the plain space) written as Go escapes such as \x1b or
// ‮; printable text is unchanged.
func escapeText(s string) string {
	if strings.IndexFunc(s, needsEscape) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if !needsEscape(r) {
			b.WriteRune(r)
			continue
		}
		quoted := strconv.QuoteRuneToASCII(r)
		b.WriteString(quoted[1 : len(quoted)-1])
	}
	return b.String()
}

func needsEscape(r rune) bool { return r != ' ' && !strconv.IsPrint(r) }

// newMissingError reports several references whose paths are not secrets.
func newMissingError(refs []*RefError, hint string) *Error {
	described := make([]string, len(refs))
	for i, r := range refs {
		described[i] = describeRef(r.Var, r.Ref)
	}
	detail := strings.Join(described, ", ")
	msg := "gopass has no secret at these paths: " + detail + "; " + hint
	return &Error{Cause: ErrPathNotFound, Detail: detail, Refs: refs, msg: msg}
}

func compose(cause, detail, hint string) string {
	msg := cause
	if detail != "" {
		msg += ": " + detail
	}
	if hint != "" {
		msg += "; " + hint
	}
	return msg
}

const maxDetailRunes = 160

var ansiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// summarizeStderr keeps the first line of gopass stderr, without terminal
// escapes or control characters, capped in length. It returns "" when the line
// contains any of the values already read, so a leak on stderr cannot travel
// into an error. Only for commands that never decrypt (--version, ls): the
// stderr of a failed show is never quoted (classifyShow).
func summarizeStderr(stderr []byte, knownValues []string) string {
	line, _, _ := strings.Cut(string(stderr), "\n")
	line = ansiSequence.ReplaceAllString(line, "")
	line = strings.TrimSpace(strings.Map(dropInvisible, line))
	if containsAny(line, knownValues) {
		return ""
	}
	return capRunes(line, maxDetailRunes)
}

func dropInvisible(r rune) rune {
	if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
		return -1
	}
	return r
}

func capRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "..."
}

func containsAny(s string, values []string) bool {
	for _, v := range values {
		if v != "" && strings.Contains(s, v) {
			return true
		}
	}
	return false
}
