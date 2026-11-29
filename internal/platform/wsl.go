package platform

import (
	"errors"
	"io/fs"
	"path"
	"strings"
)

// wslForbidden reports a path that detection in WSL never looks at: a
// Windows drive mount (/mnt/<letter>) or anything under /proc. /proc's links
// (/proc/<pid>/root, /proc/self/cwd, /proc/<pid>/fd/<n>...) lead into other
// roots and mount namespaces, and their text is not always the path they
// reach, so a path through them cannot be judged; no package manager lives
// there.
func wslForbidden(p string) bool {
	c := path.Clean(p)
	return isWindowsMount(c) || c == "/proc" || strings.HasPrefix(c, "/proc/")
}

// maxLinks is the number of links one resolution follows (Linux: 40).
const maxLinks = 40

var (
	errTooManyLinks = errors.New("too many levels of symbolic links")
	errNoLinkProbe  = errors.New("the probe cannot read links, so the path cannot be judged")
)

// wslResolver resolves paths link by link for one detection. Every path is
// judged (wslForbidden) before it is looked at with Lstat, and every link
// target is judged before it is followed, so nothing under a Windows drive
// mount or /proc is touched, not even by the resolution itself.
type wslResolver struct {
	lp    LinkProbe
	cache map[string]string // path -> resolved path
}

func newWSLResolver(p Probe) *wslResolver {
	lp, _ := p.(LinkProbe)
	return &wslResolver{lp: lp, cache: map[string]string{}}
}

// resolve returns p with every symbolic link resolved, or an error: a path
// that is or leads to a forbidden one is errRefused; a missing element is
// the Lstat error (fs.ErrNotExist).
func (r *wslResolver) resolve(p string) (string, error) {
	if r.lp == nil {
		return "", &fs.PathError{Op: "resolve", Path: p, Err: errNoLinkProbe}
	}
	if !strings.HasPrefix(p, "/") || wslForbidden(p) {
		return "", &fs.PathError{Op: "resolve", Path: p, Err: errRefused}
	}
	if got, ok := r.cache[p]; ok {
		return got, nil
	}
	got, err := r.walk(p)
	if err != nil {
		return "", err
	}
	r.cache[p] = got
	return got, nil
}

func (r *wslResolver) walk(p string) (string, error) {
	done := "/" // resolved so far: holds no link
	rest := splitPath(p)
	links := 0
	for len(rest) > 0 {
		elem := rest[0]
		rest = rest[1:]
		switch elem {
		case "", ".":
			continue
		case "..":
			done = path.Dir(done) // done holds no link, so its parent is real
			continue
		}
		next := path.Join(done, elem)
		if wslForbidden(next) {
			return "", &fs.PathError{Op: "resolve", Path: p, Err: errRefused}
		}
		fi, err := r.lp.Lstat(next)
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			if len(rest) > 0 && !fi.IsDir() {
				return "", &fs.PathError{Op: "resolve", Path: next, Err: errNotDir}
			}
			done = next
			continue
		}
		if links++; links > maxLinks {
			return "", &fs.PathError{Op: "resolve", Path: p, Err: errTooManyLinks}
		}
		target, err := r.lp.Readlink(next)
		if err != nil {
			return "", err
		}
		if target == "" {
			return "", &fs.PathError{Op: "resolve", Path: next, Err: fs.ErrNotExist}
		}
		// The target text is judged before anything of it is looked at.
		if strings.HasPrefix(target, "/") {
			if wslForbidden(target) {
				return "", &fs.PathError{Op: "resolve", Path: p, Err: errRefused}
			}
			done = "/"
		}
		rest = append(splitPath(target), rest...)
	}
	return done, nil
}

func splitPath(p string) []string {
	return strings.Split(strings.Trim(p, "/"), "/")
}
