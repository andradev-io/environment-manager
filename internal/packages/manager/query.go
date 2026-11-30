package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// Presence is a manager's answer to "is this package installed?" (phase 5
// plan, section 3.2). The zero value is PresenceUnknown: when envmgr cannot
// tell, it runs nothing for the entry (an install of an installed package may
// upgrade it).
type Presence int

// Presence values.
const (
	PresenceUnknown Presence = iota
	Installed
	NotInstalled
)

func (p Presence) String() string {
	switch p {
	case Installed:
		return "installed"
	case NotInstalled:
		return "not installed"
	}
	return "unknown"
}

// Class is what an install command's exit code means (section 3.3). The zero
// value is Failed, so a Verdict nobody filled in never reads as a success.
// Every class still needs the verification query: Success and Already count
// only when the package is then reported installed.
type Class int

// Class values.
const (
	// Failed: the install failed (or the code is not known).
	Failed Class = iota
	// Success: the command reports success.
	Success
	// Already: the command reports the package was already installed.
	Already
	// RebootNeeded: installed, a restart finishes it.
	RebootNeeded
	// NeedsPerson: nothing more can be done without a person (agreements,
	// elevation, policy, a restart first, a cancelled installer).
	NeedsPerson
	// ManagerBroken: the manager itself cannot work now (dnf's lock); stop
	// this manager's remaining entries for the run.
	ManagerBroken
)

func (c Class) String() string {
	switch c {
	case Success:
		return "success"
	case Already:
		return "already installed"
	case RebootNeeded:
		return "reboot needed"
	case NeedsPerson:
		return "needs a person"
	case ManagerBroken:
		return "manager broken"
	}
	return "failed"
}

// Verdict is the meaning of one exit code. Reason says what happened
// ("apt-get exited 100"); Hint, when set, what the person can do.
type Verdict struct {
	Class  Class
	Reason string
	Hint   string
}

// QueryLimit is how long one query may run before the runner kills it.
const QueryLimit = 30 * time.Second

// Query is what a query needs from its caller. Nothing in this package
// starts a program except through Runner, or reads a file except through
// Files.
type Query struct {
	// Runner starts the query programs (proc.Runner.Query only; never Attach).
	Runner proc.Runner
	// Env is the environment of the user's own tools (brew, nix, flatpak,
	// winget, choco), already cleaned by the caller (shell.CleanEnviron). It
	// must not be nil. The tools of the root managers (dpkg-query, apt-cache,
	// rpm, dnf, pacman) never get it: their answers decide what runs as root,
	// so they get a fixed environment (RootQueryEnv).
	Env []string
	// Dir is the working directory of every query: an absolute path to an
	// existing empty folder the caller created (so no argument can be read as
	// a local file). Required.
	Dir string
	// Files is read-only file access for the managers whose presence is read
	// from files (scoop, and the choco package folder). The caller passes a
	// guarded probe (no network share, nothing under a WSL drive mount). nil:
	// those answers are unknown.
	Files platform.Probe
}

// Querier is the read-only side of a driver. Every method refuses (with an
// error) a source or manager info Install would refuse.
type Querier interface {
	// Installed asks whether s is installed. It returns Installed or
	// NotInstalled with a nil error, or PresenceUnknown with a non-nil error
	// that matches ErrUnknown (and ErrNeedsPerson when only a person can
	// unblock the query, such as winget's agreements). An answer that was cut
	// (Result.Overflow), a runner error, an unexpected exit code or any output
	// the driver cannot read exactly is unknown, never "not installed".
	// NotInstalled needs positive evidence: a complete listing of what is
	// installed without the name, a documented "not found" code, or a
	// documented "not found" text in the C locale on the captured standard
	// error. A non-zero exit alone (which most tools also give for any
	// error) is unknown.
	Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error)
	// PreflightRequired reports whether an install needs Available first
	// (apt, dnf, pacman: names that are not exact may install other things).
	PreflightRequired() bool
	// PreflightProven reports whether the preflight has been shown to work
	// by the container tests (section 3.4). While it is false for a manager
	// that requires one, the engine installs nothing with that manager: its
	// entries are manual. Managers without a preflight report true.
	PreflightProven() bool
	// Available is the exact-name preflight. It returns true with a nil error
	// only on a positive exact match. Otherwise it returns false and an
	// error: matching ErrNotFound when the manager answered that no package
	// has that exact name (the error's text carries the hint, such as
	// --refresh), else matching ErrUnknown. A manager without a preflight
	// returns false and an error matching ErrNoPreflight.
	Available(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (bool, error)
	// Classify maps an install command's exit code to a verdict. unattended
	// changes only the hints.
	Classify(exit int, unattended bool) Verdict
}

// Query errors.
var (
	// ErrUnknown: the query could not tell; run nothing for the entry.
	ErrUnknown = errors.New("could not tell")
	// ErrNotFound: the manager answered that the exact name does not exist.
	ErrNotFound = errors.New("no such package")
	// ErrNeedsPerson: the query is blocked by something only a person can
	// accept or fix.
	ErrNeedsPerson = errors.New("needs a person")
	// ErrNoPreflight: the manager has no preflight (PreflightRequired is
	// false); Available is not to be called.
	ErrNoPreflight = errors.New("this manager has no exact-name preflight")
	// ErrManagerUnusable: the manager itself cannot be used by envmgr (choco
	// older than 2.0); every query of it will fail the same way, so the
	// engine may stop the manager for the run. Such an error also matches
	// ErrUnknown.
	ErrManagerUnusable = errors.New("manager not usable")
)

// QueryError is every error Installed and Available return. It matches
// ErrUnknown unless NotFound is set (then ErrNotFound), ErrNeedsPerson when
// NeedsPerson is set, ErrManagerUnusable when Unusable is set, and whatever
// Err matches (ErrUnsafe or ErrUnavailable for refused input,
// context.Canceled when the run was interrupted).
type QueryError struct {
	Manager     pkgid.Manager
	Reason      string // envmgr's own text; never raw program output
	Hint        string
	NeedsPerson bool
	NotFound    bool
	// Unusable: the manager cannot be used at all (ErrManagerUnusable).
	Unusable bool
	Err      error
}

func (e *QueryError) Error() string {
	var b strings.Builder
	b.WriteString(string(e.Manager))
	b.WriteString(": ")
	b.WriteString(e.Reason)
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	if e.Hint != "" {
		b.WriteString(" (")
		b.WriteString(e.Hint)
		b.WriteString(")")
	}
	return b.String()
}

// Is matches the sentinels described on QueryError.
func (e *QueryError) Is(target error) bool {
	switch target {
	case ErrUnknown:
		return !e.NotFound
	case ErrNotFound:
		return e.NotFound
	case ErrNeedsPerson:
		return e.NeedsPerson
	case ErrManagerUnusable:
		return e.Unusable
	}
	return false
}

func (e *QueryError) Unwrap() error { return e.Err }

func unknownf(m pkgid.Manager, format string, a ...any) *QueryError {
	return &QueryError{Manager: m, Reason: fmt.Sprintf(format, a...)}
}

func notFound(m pkgid.Manager, id, hint string) *QueryError {
	return &QueryError{Manager: m, Reason: fmt.Sprintf("no package is named exactly %s", quote(id)), Hint: hint, NotFound: true}
}

func refusedQuery(m pkgid.Manager, err error) *QueryError {
	return &QueryError{Manager: m, Reason: "query refused", Err: err}
}

func noPreflight(m pkgid.Manager) error {
	return fmt.Errorf("%s: %w", m, ErrNoPreflight)
}

// checkQuery validates the caller's Query. windows selects the form of Dir.
// needRunner is false for scoop, whose presence is read from files.
func checkQuery(m pkgid.Manager, q Query, windows, needRunner bool) *QueryError {
	switch {
	case needRunner && q.Runner == nil:
		return refusedQuery(m, unsafe("no runner"))
	case q.Env == nil:
		return refusedQuery(m, unsafe("no environment (a query never runs with a nil environment)"))
	}
	if windows {
		if !cleanWindowsDir(q.Dir) {
			return refusedQuery(m, unsafe("working directory %s is not a clean absolute drive path", quote(q.Dir)))
		}
	} else if !cleanUnixDir(q.Dir) {
		return refusedQuery(m, unsafe("working directory %s is not a clean absolute path", quote(q.Dir)))
	}
	return nil
}

func cleanUnixDir(p string) bool {
	return strings.HasPrefix(p, "/") && cleanPathText(p) && !strings.Contains(p, "/../") && !strings.HasSuffix(p, "/..")
}

// cleanWindowsDir: X:\... only (no UNC or device path, so no share is
// contacted), no quote, wildcard, stream or "..".
func cleanWindowsDir(p string) bool {
	return len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && p[2] == '\\' && cleanPathText(p) &&
		!strings.ContainsAny(p, `"/*?<>|`) && !strings.Contains(p[2:], ":") && !strings.Contains(p, `\..\`) && !strings.HasSuffix(p, `\..`)
}

// maxQueryStderr caps the standard error a query keeps. More than that is
// not an answer envmgr can read: the query is unknown.
const maxQueryStderr = 64 << 10

// stderrBuffer keeps at most maxQueryStderr bytes of a query's standard
// error and swallows the rest (so the program never blocks), noting that it
// was cut. The runner copies into it from its own goroutine.
type stderrBuffer struct {
	mu       sync.Mutex
	data     []byte
	overflow bool
}

func (b *stderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := p
	if room := maxQueryStderr - len(b.data); len(p) > room {
		b.overflow = true
		kept = p[:max(room, 0)]
	}
	b.data = append(b.data, kept...)
	return len(p), nil
}

func (b *stderrBuffer) result() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.data...), b.overflow
}

// queryOutput is what one query answered: its exit code and both outputs,
// complete (a cut output never gets here).
type queryOutput struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
}

// run starts one query and turns a runner error or a cut output (standard
// output or error) into a QueryError. Stdin is the null device; standard
// error is captured (bounded) so that a failure can be told from a
// documented "not found".
func (q Query) run(ctx context.Context, m pkgid.Manager, path string, args, env []string) (queryOutput, *QueryError) {
	if env == nil {
		env = []string{}
	}
	errOut := &stderrBuffer{}
	spec := proc.Spec{Path: path, Args: args, Env: env, Dir: q.Dir, Stderr: errOut}
	res, err := q.Runner.Query(ctx, spec, QueryLimit)
	if err != nil {
		return queryOutput{}, &QueryError{Manager: m, Reason: "the query did not finish", Err: err}
	}
	stderr, cut := errOut.result()
	if res.Overflow || cut {
		return queryOutput{}, unknownf(m, "the query's output was too long to read")
	}
	return queryOutput{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: stderr}, nil
}

// onlyLines reports whether out holds at least one non-blank line and every
// non-blank line (trimmed) is want.
func onlyLines(out []byte, want string) bool {
	lines := outputLines(out, false)
	if len(lines) == 0 {
		return false
	}
	for _, l := range lines {
		if l != want {
			return false
		}
	}
	return true
}

// idListing returns the lines of a program's list of installed ids of
// manager m, or false when any line is not a valid id of m (pkgid.CheckID):
// an error or warning message ("Warning:", "==>"), a table or a version
// column, not a listing. header, when not "", is a column title accepted as
// the first line only, and only above at least one id: a listing that is only
// its title is not one envmgr knows.
func idListing(m pkgid.Manager, out []byte, header string) ([]string, bool) {
	lines := outputLines(out, false)
	if header != "" && len(lines) > 0 && lines[0] == header {
		if len(lines) == 1 {
			return nil, false
		}
		lines = lines[1:]
	}
	for _, l := range lines {
		if pkgid.CheckID(m, l) != nil {
			return nil, false
		}
	}
	return lines, true
}

// stderrErrorMarkers are texts that, anywhere on a listing's standard error
// (compared ignoring case), say the listing may be incomplete: the tools'
// own error prefixes ("error:", "Error:", "fatal") and the C-locale system
// error texts of a file or folder the tool could not read. The list is wide
// on purpose: a warning that only mentions one of them also makes the
// answer unknown.
var stderrErrorMarkers = []string{
	"error", "errno", "fatal", "fail", "denied", "not permitted", "no such file",
	"not a directory", "read-only file system", "cannot", "can't", "could not",
	"couldn't", "unable", "corrupt", "damaged", "invalid",
}

// stderrOnlyNotes reports whether a listing's standard error leaves "not
// installed" readable: it is blank, or it is a notice block, whose first
// non-blank line starts with one of prefixes (compared ignoring case, such as
// "Warning:"), and none of whose lines holds an error marker. Anything else
// (text in no known form, or any error marker) means the listing may have
// missed packages.
func stderrOnlyNotes(stderr []byte, prefixes ...string) bool {
	lines := outputLines(stderr, false)
	if len(lines) == 0 {
		return true
	}
	first := strings.ToLower(lines[0])
	known := false
	for _, p := range prefixes {
		if strings.HasPrefix(first, strings.ToLower(p)) {
			known = true
			break
		}
	}
	if !known {
		return false
	}
	for _, l := range lines {
		l = strings.ToLower(l)
		for _, mk := range stderrErrorMarkers {
			if strings.Contains(l, mk) {
				return false
			}
		}
	}
	return true
}

// RootQueryEnv is the whole environment of the root managers' query tools:
// nothing from the user (APT_CONFIG, DPKG_ADMINDIR, a profile's PATH could
// make them read another database than root's install will), and the C
// locale so their output can be read.
func RootQueryEnv() []string {
	return []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
}

// unixUserEnv is env with every locale variable replaced by LC_ALL=C. A new
// slice; never nil.
func unixUserEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name == "LANG" || name == "LANGUAGE" || name == "LC_ALL" || strings.HasPrefix(name, "LC_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "LC_ALL=C")
}

// windowsEnv is a copy of env (never nil).
func windowsEnv(env []string) []string {
	return append(make([]string, 0, len(env)), env...)
}

// lookupEnv finds name in env; ignoreCase for Windows.
func lookupEnv(env []string, name string, ignoreCase bool) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if !ok {
			continue
		}
		if k == name || ignoreCase && strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// outputLines splits output into its non-blank lines, trimmed. A literal
// "\n" (backslash, n) also splits: rpm and the two dnf versions differ in
// whether they turn the one in a query format into a newline, and no package
// name holds a backslash.
func outputLines(out []byte, literalNewline bool) []string {
	s := strings.ReplaceAll(string(out), "\r\n", "\n")
	if literalNewline {
		s = strings.ReplaceAll(s, `\n`, "\n")
	}
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func blank(out []byte) bool { return strings.TrimSpace(string(out)) == "" }

// shownList quotes up to three values read from a program's output.
func shownList(vals []string) string {
	if len(vals) > 3 {
		return quoteList(vals[:3]) + fmt.Sprintf(" and %d more", len(vals)-3)
	}
	return quoteList(vals)
}

// otherThan returns the values that are not id (compared exactly, or
// ignoring case), without repeats.
func otherThan(vals []string, id string, ignoreCase bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range vals {
		if v == id || ignoreCase && strings.EqualFold(v, id) || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// exitName is how a reason names an exit code.
func exitName(program string, exit int) string {
	return fmt.Sprintf("%s exited %d", program, exit)
}

// failedVerdict is the default verdict of a non-zero exit code.
func failedVerdict(program string, exit int, hint string) Verdict {
	return Verdict{Class: Failed, Reason: exitName(program, exit), Hint: hint}
}

func successVerdict(program string) Verdict {
	return Verdict{Class: Success, Reason: program + " exited 0"}
}

func inList(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
