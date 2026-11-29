package pkgfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

// FileName is the package file's name in the dotfiles repository and in
// ENVMGR_HOME.
const FileName = ".envmgr.packages.yaml"

// StarterExample is a package file to offer when there is none (ErrNoFile).
// It uses catalog names only, so it is valid under every policy.
const StarterExample = `version: 1
# Group names are yours; package names come from envmgr's catalog
# (envmgr packages search <text>).
groups:
  base: [git, ripgrep, fzf]
  dev:
    - go
    - node
`

// ErrNoFile is matched (errors.Is) by Locate's error when no file was given
// and neither default location has one: the command can offer
// StarterExample.
var ErrNoFile = errors.New("no package file")

// NotFoundError is Locate's error when there is no package file. Looked
// lists the default paths that were checked.
type NotFoundError struct{ Looked []string }

func (e *NotFoundError) Error() string {
	if len(e.Looked) == 0 {
		return "no package file: there is no dotfiles repository and no envmgr home to look in; pass --file"
	}
	list := make([]string, len(e.Looked))
	for i, p := range e.Looked {
		list[i] = printable(p)
	}
	return "no package file: looked for " + strings.Join(list, " and ")
}

// Is makes errors.Is(err, ErrNoFile) true.
func (e *NotFoundError) Is(target error) bool { return target == ErrNoFile }

// The file-system calls of this file; tests replace them to prove that a
// path is refused before anything looks it up, and to fake links.
var (
	osLstat    = os.Lstat
	osStat     = os.Stat
	osReadlink = os.Readlink
)

// Locate finds the package file (section 4.4, "Location"):
//
//   - explicit (--file) when given: Origin path. It must exist.
//   - else <dotfilesDir>/.envmgr.packages.yaml (the registered dotfiles
//     repository, "" when none): Origin dotfiles;
//   - else <home>/.envmgr.packages.yaml (home is the ENVMGR_HOME directory):
//     Origin home.
//
// When both defaults exist the dotfiles one is used and Ignored names the
// other. A file that is given or found but cannot be used (a directory, a
// link that leads nowhere, something other than a regular file, a path that
// cannot be looked up) is an error, never a reason to try the next
// location. With no file given and none found the error matches ErrNoFile.
//
// Locate only looks at file information; it reads no content. On Windows a
// path that names a device (NUL, CON, COM1...), or is or leads through a
// link to a device or NT path (\\.\..., \\?\..., \??\...), is refused before
// it is looked up. A network (UNC) path is looked up only when given
// explicitly: a default location on a share, or reached through a link to
// one, is an error that says to pass --file, so that planning never
// contacts a network share by itself.
func Locate(explicit, dotfilesDir, home string) (Location, error) {
	if explicit != "" {
		p, err := absolute(explicit)
		if err != nil {
			return Location{}, fmt.Errorf("package file %s: %w", printable(explicit), err)
		}
		if err := checkPath(p, true); err != nil {
			return Location{}, fmt.Errorf("package file %s: %w", printable(p), err)
		}
		fi, err := osLstat(p)
		if err != nil {
			if notExist(err) {
				return Location{}, fmt.Errorf("package file %s does not exist", printable(p))
			}
			return Location{}, fmt.Errorf("package file %s cannot be looked up: %w", printable(p), err)
		}
		if err := usable(p, fi); err != nil {
			return Location{}, err
		}
		return Location{Path: p, Origin: Origin{Kind: OriginPath, Ref: p}}, nil
	}

	type candidate struct {
		path string
		kind OriginKind
		info os.FileInfo
	}
	var found []candidate
	var looked []string
	for _, c := range []struct {
		dir, what string
		kind      OriginKind
	}{
		{dotfilesDir, "the dotfiles repository", OriginDotfiles},
		{home, "the envmgr home", OriginHome},
	} {
		if c.dir == "" {
			continue
		}
		dir, err := absolute(c.dir)
		if err != nil {
			return Location{}, fmt.Errorf("%s %s: %w", c.what, printable(c.dir), err)
		}
		p := filepath.Join(dir, FileName)
		if err := checkPath(p, false); err != nil {
			return Location{}, fmt.Errorf("package file %s in %s: %w; envmgr does not look there by itself: pass --file to use it", printable(p), c.what, err)
		}
		looked = append(looked, p)
		fi, err := osLstat(p)
		if err != nil {
			if notExist(err) {
				continue
			}
			return Location{}, fmt.Errorf("package file %s cannot be looked up: %w", printable(p), err)
		}
		if len(found) == 1 && samePath(found[0].path, p, found[0].info, fi) {
			continue // the dotfiles repository is the envmgr home
		}
		found = append(found, candidate{p, c.kind, fi})
	}
	if len(found) == 0 {
		return Location{}, &NotFoundError{Looked: looked}
	}
	use := found[0]
	if err := usable(use.path, use.info); err != nil {
		return Location{}, err
	}
	loc := Location{Path: use.path, Origin: Origin{Kind: use.kind, Ref: use.path}}
	for _, c := range found[1:] {
		loc.Ignored = append(loc.Ignored, c.path)
	}
	return loc, nil
}

// usable checks a path that exists (fi from Lstat): it must be, or be a
// link to, a regular file.
func usable(p string, fi os.FileInfo) error {
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		target, err := osStat(p)
		if err != nil {
			if notExist(err) {
				return fmt.Errorf("package file %s is a link that leads nowhere", printable(p))
			}
			return fmt.Errorf("package file %s cannot be looked up: %w", printable(p), err)
		}
		fi = target
	}
	switch m := fi.Mode(); {
	case m.IsDir():
		return fmt.Errorf("package file %s is a directory, not a file", printable(p))
	case !m.IsRegular():
		return fmt.Errorf("package file %s is not a regular file (%s)", printable(p), describeMode(m))
	}
	return nil
}

func describeMode(m fs.FileMode) string {
	switch {
	case m&fs.ModeNamedPipe != 0:
		return "a named pipe"
	case m&fs.ModeSocket != 0:
		return "a socket"
	case m&fs.ModeDevice != 0:
		return "a device"
	}
	return "type " + m.Type().String()
}

func samePath(a, b string, ai, bi os.FileInfo) bool {
	if a == b {
		return true
	}
	return ai != nil && bi != nil && os.SameFile(ai, bi)
}

func notExist(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// absolute returns p cleaned and absolute. A relative path is resolved
// against the working directory (no file-system call on a path).
func absolute(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", errors.New("the path contains a NUL byte")
	}
	if err := checkName(p); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(localForm(p))
	if err != nil {
		return "", err
	}
	return localForm(abs), nil
}

// Read returns the content of the located file, at most MaxBytes bytes. It
// checks the path again as Locate did, never blocks on a named pipe or
// device (it refuses anything but a regular file, before and after opening
// it), and refuses a file that changed type or identity between its look-up
// and its opening. It does not parse the content.
func Read(l Location) ([]byte, error) {
	if l.Path == "" {
		return nil, errors.New("no package file to read")
	}
	p := filepath.Clean(l.Path)
	if !filepath.IsAbs(p) {
		return nil, fmt.Errorf("package file %s: the path is not absolute", printable(p))
	}
	if err := checkPath(p, l.Origin.Kind == OriginPath); err != nil {
		return nil, fmt.Errorf("package file %s: %w", printable(p), err)
	}
	fi, err := osLstat(p)
	if err != nil {
		return nil, fmt.Errorf("package file %s cannot be read: %w", printable(p), err)
	}
	if err := usable(p, fi); err != nil {
		return nil, err
	}
	before, err := osStat(p)
	if err != nil {
		return nil, fmt.Errorf("package file %s cannot be read: %w", printable(p), err)
	}
	f, err := openNoBlock(p)
	if err != nil {
		return nil, fmt.Errorf("package file %s cannot be read: %w", printable(p), err)
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("package file %s cannot be read: %w", printable(p), err)
	}
	if !now.Mode().IsRegular() || !os.SameFile(before, now) {
		return nil, fmt.Errorf("package file %s changed while it was opened; try again", printable(p))
	}
	if now.Size() > MaxBytes {
		return nil, fmt.Errorf("package file %s is %d bytes; the limit is %d bytes", printable(p), now.Size(), MaxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("package file %s cannot be read: %w", printable(p), err)
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("package file %s is larger than the limit of %d bytes", printable(p), MaxBytes)
	}
	return data, nil
}

// printable returns p as it is when every character shows as itself, else
// quoted with Go escapes.
func printable(p string) string {
	for _, r := range p {
		if !unicode.IsPrint(r) || r == '"' {
			return strconv.Quote(p)
		}
	}
	return p
}
