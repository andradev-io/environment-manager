package dotfiles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// RealPath returns where a write to the absolute path p lands: for an
// existing path, the path with every link resolved, junctions included (on
// Windows the final path of an opened handle; filepath.EvalSymlinks does not
// follow junctions); for a missing one, its nearest existing ancestor
// resolved with the missing names joined. A last element that is a link
// leading nowhere counts as missing (a write replaces it).
//
// Before anything follows a link, the links and junctions in p are read top
// down without following them (Windows): a network (UNC), device or NT path,
// or one that names a device (NUL, COM1...), as p itself or as where a link
// in it leads, is an error unless allowed accepts it (nil accepts none), and
// then nothing was opened. A link to a local drive or volume is walked on.
// An existing element that cannot be resolved (other than the last one) is an
// error.
func RealPath(p string, allowed func(string) bool) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%s is not absolute", p)
	}
	if allowed == nil {
		allowed = noRemote
	}
	p = filepath.Clean(p)
	if err := remoteLink(p, allowed); err != nil {
		return "", err
	}
	cur := p
	var rest []string
	for {
		fi, err := lstat(cur)
		switch {
		case err == nil:
			real, ferr := finalPath(cur)
			if ferr == nil {
				return filepath.Join(append([]string{real}, rest...)...), nil
			}
			if len(rest) > 0 || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
				return "", fmt.Errorf("%s: %w", cur, ferr)
			}
			// p itself is a link that leads nowhere: a write replaces it
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		default:
			return "", err
		}
		up := filepath.Dir(cur)
		if up == cur {
			return p, nil // nothing of it exists
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = up
	}
}

// CheckLinks returns an error when p is, or an existing link or junction in
// it leads to, a network, device or NT path that allowed (nil: none) does not
// accept. It follows nothing: each element is read with Lstat and Readlink
// (Windows; elsewhere a path such as //host/x is local and this is a no-op).
func CheckLinks(p string, allowed func(string) bool) error {
	if allowed == nil {
		allowed = noRemote
	}
	return remoteLink(p, allowed)
}

// AllowInside returns the rule for RealPath and CheckLinks that accepts a
// network or device path when it lies, by name, inside one of roots that is
// itself such a path (a home or Documents folder on a share).
func AllowInside(roots ...string) func(string) bool {
	roots = append([]string(nil), roots...)
	return func(p string) bool { return insideRemote(p, roots...) }
}

// Real is RealPath with the guard's rule for network paths: those inside a
// home or the repository that is itself on a share.
func (g Guard) Real(p string) (string, error) { return RealPath(p, g.remoteOK) }

// IsRemoteHelper reports whether a clone source or remote URL uses git's
// remote-helper form "<name>::<address>" (fd::17, ext::...), also after
// trimming white space. Clone refuses such sources and Pull such remotes.
func IsRemoteHelper(source string) bool {
	return remoteHelper.MatchString(source) || remoteHelper.MatchString(strings.TrimSpace(source))
}
