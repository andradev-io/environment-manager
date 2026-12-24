// Package dotfiles links the files of a dotfiles repository into place.
//
// The repository describes what goes where in a manifest (the "links" section
// of its .dotfiles.config.json). envmgr never deletes a file it did not
// create: whatever is in the way is moved to a timestamped backup, and what
// envmgr made is recorded so that unlink only touches that.
package dotfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ManifestFile is the repository file that holds the manifest.
const ManifestFile = ".dotfiles.config.json"

// Link maps one file or directory of the repository to its destination.
type Link struct {
	Src  string   `json:"src"`
	Dest string   `json:"dest"`
	OS   []string `json:"os,omitempty"` // GOOS values; empty = every OS
	// Requires lists commands that must be found on PATH for the entry to be
	// linked ("requires": ["zellij"]); when one is missing the entry shows as
	// skipped. Names only, never paths; nothing is run to find them.
	Requires []string `json:"requires,omitempty"`
}

// Manifest is the part of the repository's config that envmgr reads; every
// other key (package managers, packages...) is ignored.
type Manifest struct {
	Links []Link `json:"links"`
}

// StripComments removes // and /* */ comments outside of strings, so the
// JSON-with-comments files that editors accept can be parsed.
func StripComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inStr := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
				if b[i] == '\n' {
					out = append(out, '\n')
				}
				i++
			}
			i++
		default:
			out = append(out, c)
		}
	}
	return out
}

// maxManifestBytes bounds the manifest file: a repository is data, and a
// parent can have the agent read it unattended.
const maxManifestBytes = 1 << 20

// ErrNoLinks is the manifest error (wrapped) of a manifest without links.
var ErrNoLinks = errors.New(`no "links" in the manifest`)

// missingManifest is LoadManifest's error for a repository without the file;
// it matches fs.ErrNotExist.
type missingManifest struct{ path string }

func (e *missingManifest) Error() string {
	return e.path + ` not found: add a "links" section to it (see .claude/instructions/dotfiles.md)`
}

func (e *missingManifest) Unwrap() error { return fs.ErrNotExist }

// LoadManifest reads and validates dir/.dotfiles.config.json. A missing file
// matches fs.ErrNotExist, invalid JSON is a *json.SyntaxError (or
// *json.UnmarshalTypeError) with its line, a manifest without links
// ErrNoLinks; all are wrapped with the file's path.
func LoadManifest(dir string) (Manifest, error) {
	m, _, err := loadManifest(dir)
	return m, err
}

// loadManifest is LoadManifest that also returns the sha256 (hex) of the
// bytes it read and parsed (the plan id covers them; they are read once).
func loadManifest(dir string) (Manifest, string, error) {
	p := filepath.Join(dir, ManifestFile)
	b, err := readManifest(dir)
	if errors.Is(err, os.ErrNotExist) {
		return Manifest{}, "", &missingManifest{p}
	}
	if err != nil {
		return Manifest{}, "", fmt.Errorf("%s: %w", p, err)
	}
	var m Manifest
	stripped := StripComments(b)
	if err := json.Unmarshal(stripped, &m); err != nil {
		var se *json.SyntaxError
		var te *json.UnmarshalTypeError
		switch {
		case errors.As(err, &se):
			return Manifest{}, "", fmt.Errorf("%s: line %d: %w", p, lineAt(stripped, se.Offset), err)
		case errors.As(err, &te):
			return Manifest{}, "", fmt.Errorf("%s: line %d: %w", p, lineAt(stripped, te.Offset), err)
		}
		return Manifest{}, "", fmt.Errorf("%s: %w", p, err)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, "", fmt.Errorf("%s: %w", p, err)
	}
	sum := sha256.Sum256(b)
	return m, hex.EncodeToString(sum[:]), nil
}

// readManifest reads the manifest of the repository dir. The repository
// decides what the file is, so a commit can make it a link: one that leads out
// of the repository (to a device, or on Windows to a network path, which
// opening alone would contact) is refused before anything follows it, and so
// is anything but a regular file of at most maxManifestBytes. dir itself is the
// user's own choice and may be a link or on a share. A missing file, or a link
// that leads nowhere, matches fs.ErrNotExist.
func readManifest(dir string) ([]byte, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, err := RealPath(abs, func(string) bool { return true })
	if err != nil {
		return nil, err
	}
	real, err := RealPath(filepath.Join(root, ManifestFile), AllowInside(root))
	if err != nil {
		return nil, err
	}
	if rel, err := filepath.Rel(root, real); err != nil || !filepath.IsLocal(rel) {
		return nil, errors.New("it is a link that leads out of the repository")
	}
	before, err := stat(real)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := openNoBlock(real)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !now.Mode().IsRegular() || !os.SameFile(before, now) {
		return nil, errors.New("it changed while it was opened; try again")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxManifestBytes {
		return nil, fmt.Errorf("larger than the limit of %d bytes", maxManifestBytes)
	}
	return b, nil
}

// lineAt is the 1-based line of byte offset off in b (StripComments keeps
// every line break, so it is the line of the file).
func lineAt(b []byte, off int64) int {
	if off > int64(len(b)) {
		off = int64(len(b))
	}
	if off < 0 {
		off = 0
	}
	return 1 + strings.Count(string(b[:off]), "\n")
}

// Validate checks every link: src stays inside the repository, dest is set,
// no two links share a destination.
func (m Manifest) Validate() error {
	if len(m.Links) == 0 {
		return ErrNoLinks
	}
	seen := map[string]int{}
	for i, l := range m.Links {
		n := i + 1
		if strings.TrimSpace(l.Src) == "" || strings.TrimSpace(l.Dest) == "" {
			return fmt.Errorf("link %d: src and dest are required", n)
		}
		if err := checkSrc(l.Src); err != nil {
			return fmt.Errorf("link %d: %w", n, err)
		}
		for _, r := range l.Requires {
			if err := checkRequires(r); err != nil {
				return fmt.Errorf("link %d: %w", n, err)
			}
		}
		if j, dup := seen[l.Dest]; dup {
			return fmt.Errorf("link %d: dest %q already used by link %d", n, l.Dest, j)
		}
		seen[l.Dest] = n
	}
	return nil
}

// checkRequires accepts a bare command name: no path, no spaces, no leading
// dash, so a manifest cannot make envmgr look somewhere other than PATH.
func checkRequires(name string) error {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\\ \t:*?\"<>|") {
		return fmt.Errorf("requires %q must be a command name (no path, spaces or leading dash)", name)
	}
	return nil
}

func checkSrc(src string) error {
	if filepath.IsAbs(src) || strings.HasPrefix(src, "/") || strings.HasPrefix(src, `\`) || filepath.VolumeName(src) != "" {
		return fmt.Errorf("src %q must be relative to the repository", src)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(src)))
	if clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
		return fmt.Errorf("src %q must stay inside the repository", src)
	}
	return nil
}

// pathVars are the variables a destination may use besides ~, $HOME and
// $USERPROFILE (which always mean the --home folder). Any other variable
// refuses its entry: a manifest must not be able to print or write the value
// of an arbitrary variable (a token, say).
var pathVars = []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA"}

// refusedDest is an expansion error that refuses only its entry (BuildPlan
// marks it refused) instead of the whole manifest.
type refusedDest struct{ msg string }

func (e *refusedDest) Error() string { return e.msg }

func refuse(format string, a ...any) error { return &refusedDest{fmt.Sprintf(format, a...)} }

// ExpandDest expands ~, $VAR and ${VAR} in dest and requires the result to be
// absolute. ~, $HOME and $USERPROFILE always mean home (the --home folder), so
// that one entry cannot write to another home than the one being checked; the
// other variables expanded are pathVars. Any other variable, any other
// syntax after a "$" that names something ($1, $$, ${A:-b}, an unclosed
// "${"...), and a network (UNC) or device path (\\host\share, //host/share,
// \\?\..., \\.\...; also when a variable produced it), unless it lies inside a
// home that is itself on one, is an error naming what was refused, never a
// variable's value. A lone "$" (before "/" or at the end) is kept.
func ExpandDest(dest, home string, env func(string) string) (string, error) {
	if env == nil {
		env = os.Getenv
	}
	prefix, rest := "", dest
	switch {
	case dest == "~":
		prefix, rest = home, ""
	case strings.HasPrefix(dest, "~/") || strings.HasPrefix(dest, `~\`):
		prefix, rest = home, dest[1:]
	}
	rest, err := expandVars(rest, home, env)
	if err != nil {
		return "", err
	}
	dest = prefix + rest
	// before Clean: on Unix it turns a leading "//" into "/"
	if err := remoteRefusal(dest, home); err != nil {
		return "", err
	}
	dest = filepath.Clean(filepath.FromSlash(dest))
	if err := remoteRefusal(dest, home); err != nil {
		return "", err
	}
	if !filepath.IsAbs(dest) {
		return "", fmt.Errorf("dest %q is not absolute (start it with ~ or a variable)", dest)
	}
	return dest, nil
}

// expandVars replaces $NAME and ${NAME} in s (see ExpandDest).
func expandVars(s, home string, env func(string) string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		var name, shown string
		switch c := s[i+1]; {
		case c == '{':
			end := strings.IndexByte(s[i+2:], '}')
			if end < 0 {
				return "", refuse("dest has a \"${\" without its \"}\"; envmgr expands only %s", allowedVars())
			}
			name, shown = s[i+2:i+2+end], "${"+s[i+2:i+2+end]+"}"
			i += 2 + end
			if !validVarName(name) {
				return "", refuse("dest uses %s, which envmgr does not expand (only %s)", Printable(shown), allowedVars())
			}
		case isVarStart(c):
			j := i + 1
			for j < len(s) && isVarChar(s[j]) {
				j++
			}
			name, shown = s[i+1:j], "$"+s[i+1:j]
			i = j - 1
		case c >= '0' && c <= '9' || strings.IndexByte("*#$@!?-", c) >= 0:
			return "", refuse("dest uses $%c, which envmgr does not expand (only %s)", c, allowedVars())
		default:
			b.WriteByte('$') // not followed by a name: a plain "$"
			continue
		}
		v, err := pathVar(name, shown, home, env)
		if err != nil {
			return "", err
		}
		b.WriteString(v)
	}
	return b.String(), nil
}

// pathVar is the value of an allowed variable; any other one is refused by
// name (its value is never read).
func pathVar(name, shown, home string, env func(string) string) (string, error) {
	if isHomeVar(name) {
		return home, nil
	}
	for _, p := range pathVars {
		if sameVar(name, p) {
			if v := env(p); v != "" {
				return v, nil
			}
			return "", fmt.Errorf("dest uses $%s, which is not set", p)
		}
	}
	return "", refuse("dest uses %s, which envmgr does not expand (only %s)", Printable(shown), allowedVars())
}

func allowedVars() string {
	return "~, $HOME, $USERPROFILE, $" + strings.Join(pathVars, ", $")
}

func isVarStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isVarChar(c byte) bool  { return isVarStart(c) || c >= '0' && c <= '9' }

func validVarName(n string) bool {
	if n == "" || !isVarStart(n[0]) {
		return false
	}
	for i := 1; i < len(n); i++ {
		if !isVarChar(n[i]) {
			return false
		}
	}
	return true
}

// sameVar compares variable names the way the OS does (any case on Windows).
func sameVar(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// isHomeVar reports whether name is HOME or USERPROFILE (any case on Windows,
// where variable names are case-insensitive).
func isHomeVar(name string) bool {
	return sameVar(name, "HOME") || sameVar(name, "USERPROFILE")
}

// isRemotePath reports whether p is a network (UNC) path (\\host\share,
// //host/share), a device path (\\?\..., \\.\...: any path starting with two
// separators) or a path in the NT object namespace (\??\UNC\host\share,
// \??\C:\...; either separator, which Windows and Go both accept there).
// Looking one up on Windows can open an SMB connection to its host.
func isRemotePath(p string) bool {
	return len(p) >= 2 && isSep(p[0]) && isSep(p[1]) || isNTPath(p)
}

// isNTPath reports whether p starts with \??\ (or /??/, \??/ ...): an NT
// object namespace path, which Windows passes on without converting it.
func isNTPath(p string) bool {
	return len(p) >= 3 && isSep(p[0]) && p[1] == '?' && p[2] == '?' && (len(p) == 3 || isSep(p[3]))
}

func isSep(c byte) bool { return c == '/' || c == '\\' }

// isUNCName reports whether p is a plain network path \\host\share\... (not
// a device path \\?\..., \\.\... or an NT path).
func isUNCName(p string) bool {
	return len(p) >= 3 && isSep(p[0]) && isSep(p[1]) && p[2] != '?' && p[2] != '.' && !isSep(p[2])
}

// remoteRefusal refuses a network, device or NT path unless it lies inside
// one of homes that is itself such a path (a home on a network share), and
// (Windows) a path with an element that names a device (NUL, CON, COM1...).
// It reads nothing from the disk.
func remoteRefusal(p string, homes ...string) error {
	if n := deviceElement(p); n != "" {
		return refuse("dest %s names the Windows device %s; envmgr does not look device names up", Printable(p), Printable(n))
	}
	if !isRemotePath(p) || insideRemote(p, homes...) {
		return nil
	}
	return refuse("dest %s is a network (UNC) or device path; envmgr does not look such paths up", Printable(p))
}

// isDeviceBase reports whether name, with anything from its first dot or
// colon on and trailing spaces dropped, is a reserved Windows device name:
// CON, PRN, AUX, NUL, COM0-9, LPT0-9 (also with superscript digits), CONIN$,
// CONOUT$. Such a name opens the device in any folder on older Windows (with
// an extension too: NUL.txt), so it is refused with any extension.
func isDeviceBase(name string) bool {
	if i := strings.IndexAny(name, ".:"); i >= 0 {
		name = name[:i]
	}
	name = strings.ToUpper(strings.TrimRight(name, " "))
	switch name {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(name) > 3 && (strings.HasPrefix(name, "COM") || strings.HasPrefix(name, "LPT")) {
		switch name[3:] {
		case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3":
			return true
		}
	}
	return false
}

// deviceElements returns the first element of p (split at either separator)
// that names a Windows device, or "".
func deviceElements(p string) string {
	for _, e := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if isDeviceBase(e) {
			return e
		}
	}
	return ""
}

// insideRemote reports whether p lies, by name, inside one of roots that is a
// network or device path.
func insideRemote(p string, roots ...string) bool {
	for _, r := range roots {
		if r != "" && isRemotePath(r) && hasPrefix(split(filepath.Clean(filepath.FromSlash(p))), split(filepath.Clean(filepath.FromSlash(r)))) {
			return true
		}
	}
	return false
}

// appliesTo reports whether the link is meant for goos.
func (l Link) appliesTo(goos string) bool {
	if len(l.OS) == 0 {
		return true
	}
	for _, o := range l.OS {
		if strings.EqualFold(o, goos) {
			return true
		}
	}
	return false
}

// samePath compares two paths the way the OS does.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
