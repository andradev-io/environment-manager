package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// This file holds the per-file logic of `envmgr hook --install|--uninstall`
// so that the command and the setup wizard share it: Inspect reads the state
// of every profile file of a shell, FileState.Plan and PlanFiles compute the
// changes (optionally for some files only), ApplyChange and ApplyFiles write
// them, re-checking the file and keeping a one-time backup first.

// Op is what is done to a profile file.
type Op int

const (
	OpInstall Op = iota
	OpUninstall
)

// State is what a profile file holds, as read by Inspect.
type State int

const (
	StateAbsent              State = iota // the file does not exist (or is a dangling symlink)
	StateNoBlock                          // the file exists without an envmgr block
	StateCurrent                          // the block is there and install would change nothing
	StateStale                            // a block is there but differs (old binary path, old format, edited)
	StateManual                           // no block, but a line already runs "envmgr hook <shell>"
	StateDamaged                          // unbalanced or repeated markers (Err is a *DamagedError)
	StateUnsupportedEncoding              // not UTF-8/ANSI text (Err is an *EncodingError)
	StateUnreadable                       // the file cannot be read (Err is a *ReadError)
)

func (s State) String() string {
	switch s {
	case StateAbsent:
		return "absent"
	case StateNoBlock:
		return "no block"
	case StateCurrent:
		return "current"
	case StateStale:
		return "stale"
	case StateManual:
		return "manual"
	case StateDamaged:
		return "damaged"
	case StateUnsupportedEncoding:
		return "unsupported encoding"
	case StateUnreadable:
		return "unreadable"
	}
	return fmt.Sprintf("State(%d)", int(s))
}

// Variants of the PowerShell profile files (FileState.Variant); the same
// words as the setup wizard's shell variants.
const (
	VariantWindowsPowerShell = "windows-powershell" // Windows PowerShell 5.1 (Windows only)
	VariantPwsh              = "pwsh"               // PowerShell 7+
)

// ErrUnreadable marks a profile file that cannot be read (*ReadError).
var ErrUnreadable = errors.New("profile file cannot be read")

// ErrChangedOnDisk is returned by ApplyChange when the file no longer holds
// the content the change was planned from; nothing is written.
var ErrChangedOnDisk = errors.New("the file changed after it was read; nothing was written")

// ReadError says why a profile file could not be read.
type ReadError struct {
	Err error
}

func (e *ReadError) Error() string { return "it cannot be read: " + e.Err.Error() }

// Unwrap matches both ErrUnreadable and the underlying error.
func (e *ReadError) Unwrap() []error { return []error{ErrUnreadable, e.Err} }

// FileState is one profile file of a shell as Inspect found it. It holds what
// was read, so Plan computes the change without reading the content again.
type FileState struct {
	Shell shell.Kind
	Path  string
	// Variant is VariantWindowsPowerShell or VariantPwsh for PowerShell
	// profiles, "" for other shells.
	Variant string
	// Real is the file a write goes to: Path itself, or the resolved target
	// when Path is a symlink (for example into a dotfiles repository). "" when
	// the file does not exist or cannot be resolved.
	Real  string
	State State
	// Err says why the file is damaged, not text or unreadable; nil otherwise.
	Err error
	// ManualLines are the 1-based lines that already run "envmgr hook <shell>"
	// by hand (StateManual).
	ManualLines []int
	Content     string // current content ("" when absent or unreadable)
	Exists      bool
	Block       string // the block install writes
}

// Installed reports whether the shell already loads the hook from this file:
// the block is current, or a line of the user's runs it.
func (s FileState) Installed() bool {
	return s.State == StateCurrent || s.State == StateManual
}

// Plan returns the change op would make to the file, refused (see
// Change.Refused) when the file must be left alone: damaged, not text,
// unreadable, or (for a change that writes) not writable.
func (s FileState) Plan(op Op) Change {
	if s.State == StateUnreadable {
		return refuse(s.Path, "", false, s.Err)
	}
	var c Change
	if op == OpInstall {
		c = PlanInstall(s.Path, s.Content, s.Exists, s.Block)
	} else {
		c = PlanUninstall(s.Path, s.Content, s.Exists)
	}
	return CheckWrite(c)
}

// Describe is the state word the command prints for op on this file.
func (s FileState) Describe(op Op) string {
	return DescribeChange(s.Plan(op), op)
}

// DescribeChange is the state word for a planned change: for install
// "already installed", "updated", "created" or "installed"; for uninstall
// "not installed" or "removed"; for a refused file "damaged", "unsupported
// encoding", "not writable" or "unreadable".
func DescribeChange(c Change, op Op) string {
	if c.Refused != nil {
		return RefusalWord(c.Refused)
	}
	install := op == OpInstall
	switch {
	case install && !c.Changed:
		return "already installed"
	case install && c.Had:
		return "updated"
	case install && !c.Exists:
		return "created"
	case install:
		return "installed"
	case !c.Had:
		return "not installed"
	}
	return "removed"
}

// RefusalWord is the state word for a file left alone because of err.
func RefusalWord(err error) string {
	switch {
	case errors.Is(err, ErrUnsupportedEncoding):
		return "unsupported encoding"
	case errors.Is(err, ErrNotWritable):
		return "not writable"
	case errors.Is(err, ErrUnreadable):
		return "unreadable"
	case errors.Is(err, ErrChangedOnDisk):
		return "changed"
	}
	return "damaged"
}

// Inspect reads every profile file of shell k (ProfilePaths) and reports its
// state, with the block that install would write for p.Exe. It writes
// nothing. An error means the files could not be listed or the block could
// not be built; a file that cannot be read is StateUnreadable instead.
func Inspect(k shell.Kind, e Env, p Params) ([]FileState, error) {
	paths, err := ProfilePaths(k, e)
	if err != nil {
		return nil, err
	}
	block, err := Block(k, p.Exe, e.GOOS)
	if err != nil {
		return nil, err
	}
	states := make([]FileState, 0, len(paths))
	for i, path := range paths {
		s := InspectFile(k, path, block)
		if k == shell.PowerShell {
			s.Variant = VariantPwsh
			if e.GOOS == "windows" && i == 0 {
				s.Variant = VariantWindowsPowerShell
			}
		}
		states = append(states, s)
	}
	return states, nil
}

// InspectFile reads one profile file of shell k and reports its state for
// block. It writes nothing.
func InspectFile(k shell.Kind, path, block string) FileState {
	s := FileState{Shell: k, Path: path, Block: block}
	cur, exists, err := ReadFile(path)
	if err != nil {
		s.State, s.Err = StateUnreadable, &ReadError{Err: err}
		return s
	}
	s.Content, s.Exists = cur, exists
	if exists {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			s.Real = real
		}
	}
	if err := checkContent(cur); err != nil {
		s.Err = err
		s.State = StateDamaged
		if errors.Is(err, ErrUnsupportedEncoding) {
			s.State = StateUnsupportedEncoding
		}
		return s
	}
	c := PlanInstall(path, cur, exists, block)
	switch {
	case !exists:
		s.State = StateAbsent
	case c.Had && !c.Changed:
		s.State = StateCurrent
	case c.Had:
		s.State = StateStale
	default:
		s.ManualLines = manualLines(k, cur)
		s.State = StateNoBlock
		if len(s.ManualLines) > 0 {
			s.State = StateManual
		}
	}
	return s
}

// manualPatterns match a line that runs "envmgr hook <shell>" (any path to
// the binary, quoted or not, `& (...)` for PowerShell).
var manualPatterns = map[shell.Kind]*regexp.Regexp{}

func init() {
	names := map[shell.Kind]string{
		shell.Bash: "bash", shell.Zsh: "zsh", shell.Fish: "fish",
		shell.PowerShell: "(?:powershell|pwsh|ps)", // the names shell.Parse accepts
	}
	for k, name := range names {
		manualPatterns[k] = regexp.MustCompile(`(?i)(^|[^\w.-])envmgr(\.exe)?["']?\)?\s+hook\s+` + name + `\b`)
	}
}

// manualLines returns the lines of content (1-based) that are not comments
// and already run the hook of shell k. Only called for a file without an
// envmgr block.
func manualLines(k shell.Kind, content string) []int {
	re := manualPatterns[k]
	if re == nil {
		return nil
	}
	var lines []int
	for i, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(strings.TrimPrefix(line, utf8BOM))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if re.MatchString(t) {
			lines = append(lines, i+1)
		}
	}
	return lines
}

// PlanFiles returns the change op makes to each file selected by only (nil:
// every file), in order. Unselected files are left out. Each change is
// refused, as in FileState.Plan, when its file must be left alone.
func PlanFiles(states []FileState, op Op, only func(FileState) bool) []Change {
	var cs []Change
	for _, s := range states {
		if only != nil && !only(s) {
			continue
		}
		cs = append(cs, s.Plan(op))
	}
	return cs
}

// BackupInfix separates a profile file's name from the timestamp of its
// one-time backup: <file>.envmgr-hook-bak-<UTC time>. It differs from the
// dotfiles backups (<dest>.envmgr-bak-...) so that a backup made by
// "dotfiles link" is not mistaken for this one.
const BackupInfix = ".envmgr-hook-bak-"

const backupStamp = "20060102-150405"

// ApplyOptions control ApplyChange and ApplyFiles. The zero value keeps a
// backup.
type ApplyOptions struct {
	// NoBackup skips the one-time backup.
	NoBackup bool
	// Now gives the backup timestamp; nil means time.Now.
	Now func() time.Time
}

func (o ApplyOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Backups lists the one-time backups of the profile file at path (next to
// it), sorted by name (oldest first).
func Backups(path string) ([]string, error) {
	dir, prefix := filepath.Dir(path), filepath.Base(path)+BackupInfix
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) && !e.IsDir() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil // ReadDir sorts by name; the timestamp sorts by time
}

// NeedsBackup reports whether applying c makes the one-time backup: c writes
// an existing, non-empty file that has no backup yet. An error means the
// backups could not be listed (ApplyChange then writes nothing).
func NeedsBackup(c Change) (bool, error) {
	if c.Refused != nil || !c.Changed || !c.Exists || c.Before == "" {
		return false, nil
	}
	baks, err := Backups(c.Path)
	if err != nil {
		return false, err
	}
	return len(baks) == 0, nil
}

// BackupName is the name the one-time backup of path gets at time now (a
// numeric suffix is added when that name is taken).
func BackupName(path string, now time.Time) string {
	return path + BackupInfix + now.UTC().Format(backupStamp)
}

// stageHook lets tests stop ApplyChange after a stage ("backup": the backup
// is written, the profile not yet). nil in production.
var stageHook func(stage string) error

// linkFile is os.Link (replaced in tests to simulate a file system without
// hard links).
var linkFile = os.Link

// ApplyChange writes c like Apply, after checking that the file still holds
// what c was planned from, and keeps a one-time backup of an existing file
// before its first change (see NeedsBackup; opt.NoBackup skips it). It returns
// the backup written now ("" when none).
//
//   - c.Refused: returned, nothing written.
//   - nothing to change: nil.
//   - the file now holds c.After already (another path to the same file was
//     just written): nothing written, nil.
//   - the file differs from c.Before: ErrChangedOnDisk, nothing written.
//   - the backup cannot be written: its error, the profile is not written.
func ApplyChange(c Change, opt ApplyOptions) (string, error) {
	if c.Refused != nil {
		return "", c.Refused
	}
	if !c.Changed {
		return "", nil
	}
	cur, exists, err := ReadFile(c.Path)
	if err != nil {
		return "", &ReadError{Err: err}
	}
	if exists && cur == c.After {
		return "", nil
	}
	if exists != c.Exists || cur != c.Before {
		return "", ErrChangedOnDisk
	}
	if err := CheckTarget(c.Path); err != nil {
		return "", err
	}
	backup := ""
	if !opt.NoBackup {
		need, err := NeedsBackup(c)
		if err != nil {
			return "", fmt.Errorf("cannot look for a backup: %w; nothing was written", err)
		}
		if need {
			if backup, err = writeBackup(c.Path, c.Before, opt.now()); err != nil {
				return "", fmt.Errorf("cannot save a backup: %w; nothing was written", err)
			}
		}
	}
	if stageHook != nil {
		if err := stageHook("backup"); err != nil {
			return backup, err
		}
	}
	return backup, Apply(c)
}

// writeBackup saves content as a new backup of path, with the file's mode.
// The name is never one that exists: the content goes to a new temp file that
// is then hard-linked to the backup name (which fails if the name exists), so
// a backup is never partial; where hard links are not supported, the backup is
// created exclusively and written directly.
func writeBackup(path, content string, now time.Time) (string, error) {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".envmgr-tmp-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, werr := f.Write([]byte(content))
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return "", err
	}
	base := BackupName(path, now)
	useLink := true
	for i := 1; i <= 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		if useLink {
			err := linkFile(tmp, name)
			if err == nil {
				return name, nil
			}
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			useLink = false // no hard links here: create the name exclusively instead
		}
		n, err := writeExclusive(name, content, mode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return n, err
	}
	return "", fmt.Errorf("no free backup name for %s", base)
}

func writeExclusive(name, content string, mode os.FileMode) (string, error) {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	_, werr := f.Write([]byte(content))
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// ApplyResult is the outcome of one change of ApplyFiles.
type ApplyResult struct {
	Change Change
	Backup string // backup written for this file ("" none)
	Err    error  // nil: written, or nothing to write
}

// ApplyFiles applies each change with ApplyChange, going on after a failure,
// and returns one result per change in order.
func ApplyFiles(cs []Change, opt ApplyOptions) []ApplyResult {
	rs := make([]ApplyResult, 0, len(cs))
	for _, c := range cs {
		bak, err := ApplyChange(c, opt)
		rs = append(rs, ApplyResult{Change: c, Backup: bak, Err: err})
	}
	return rs
}
