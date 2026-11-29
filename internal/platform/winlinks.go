package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// WindowsLinkCheck judges the symbolic links and junctions on a Windows
// path before the path is looked at, so that a local link to a share
// (\\server\share) or to a drive driveOK refuses is never followed. Each
// element of the path is looked at with Lstat (which does not follow it),
// top down. An element that is a link Go can read (os.Readlink: symbolic
// links and junctions) has its target judged by its text, before it is
// followed:
//
//   - a UNC, device or volume-GUID target, a drive-relative one (C:x), or
//     one that starts with a single backslash (an NT namespace path such as
//     \Device\Mup\server\share, which Readlink returns as it is and which
//     cannot be told from a path from the drive root: see winLinkTarget)
//     is refused;
//   - an absolute or relative target is joined to the link's folder and
//     cleaned (lexically), and must then be a plain drive-letter path
//     (cleanDrivePath) on a drive driveOK accepts;
//   - the check then goes on with the target followed by the rest of the
//     path, so chains are judged too (at most maxLinks links).
//
// A reparse point Readlink cannot read (an app execution alias, a cloud
// file placeholder, a deduplicated file) is not a link by name and is not
// followed by envmgr. A missing element ends the check: nothing more can be
// followed, and the lookup that comes next finds nothing either.
//
// It returns p itself (the system follows the links it has judged). A nil
// links refuses every path. Results are cached, so one LinkCheck serves one
// detection.
func WindowsLinkCheck(links LinkProbe, driveOK func(p string) error) LinkCheck {
	w := &winLinks{lp: links, driveOK: driveOK, cache: map[string]error{}}
	return func(p string) (string, error) {
		if err := w.check(p); err != nil {
			return "", err
		}
		return p, nil
	}
}

type winLinks struct {
	lp      LinkProbe
	driveOK func(p string) error
	cache   map[string]error
}

func (w *winLinks) check(p string) error {
	if err, ok := w.cache[strings.ToLower(p)]; ok {
		return err
	}
	err := w.walk(p)
	w.cache[strings.ToLower(p)] = err
	return err
}

func (w *winLinks) refuse(p, why string) error {
	return &fs.PathError{Op: "resolve", Path: p, Err: fmt.Errorf("%w: %s", ErrPathRefused, why)}
}

func (w *winLinks) walk(p string) error {
	if w.lp == nil {
		return &fs.PathError{Op: "resolve", Path: p, Err: errNoLinkProbe}
	}
	cur := p
	links := 0
restart:
	if !cleanDrivePath(cur) {
		return w.refuse(p, fmt.Sprintf("%s is not a plain drive-letter path", shown(cur)))
	}
	if w.driveOK != nil {
		if err := w.driveOK(cur); err != nil {
			return &fs.PathError{Op: "resolve", Path: p, Err: err}
		}
	}
	elems := strings.Split(strings.TrimSuffix(cur[3:], `\`), `\`)
	dir := cur[:3] // X:\
	for i, e := range elems {
		if e == "" {
			continue
		}
		next := winJoinPath(dir, e)
		fi, err := w.lp.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return &fs.PathError{Op: "resolve", Path: p, Err: err}
		}
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			target, err := w.lp.Readlink(next)
			if err == nil {
				if links++; links > maxLinks {
					return &fs.PathError{Op: "resolve", Path: p, Err: errTooManyLinks}
				}
				to, why := winLinkTarget(dir, target)
				if why != "" {
					return w.refuse(p, fmt.Sprintf("%s is a link to %s, %s", shown(next), shown(target), why))
				}
				for _, r := range elems[i+1:] {
					to = winJoinPath(to, r)
				}
				cur = to
				goto restart
			}
		}
		dir = next
	}
	return nil
}

func winJoinPath(dir, name string) string {
	return strings.TrimRight(dir, `\`) + `\` + name
}

// winLinkTarget turns a link target into the absolute drive path it names,
// relative to dir (the link's folder), or says why it is refused.
//
// A target that starts with a single backslash is refused, whatever follows.
// os.Readlink strips only the \??\X: and \??\UNC\ forms of a substitute name
// and returns every other one unchanged, so such a text is either a path
// relative to the root of the link's drive (a relative symbolic link to
// \Tools\x.exe) or an NT object-manager path that Windows follows from the
// root of the object namespace (an absolute symbolic link or a junction to
// \Device\Mup\server\share\x.exe, \DosDevices\UNC\server\share,
// \GLOBAL??\..., \RPC Control\..., which anyone can fill with object links,
// or \Windows\..., which is not C:\Windows there). Only the raw reparse data
// (the relative flag of a symbolic link, the mount-point tag of a junction)
// tells them apart, and Readlink does not return it.
func winLinkTarget(dir, target string) (string, string) {
	t := target
	for _, pre := range []string{`\??\`, `\\?\`} {
		if rest, ok := strings.CutPrefix(t, pre); ok && len(rest) >= 2 && isLetter(rest[0]) && rest[1] == ':' {
			t = rest
		}
	}
	t = strings.ReplaceAll(t, "/", `\`)
	switch {
	case strings.HasPrefix(t, `\\`) || strings.HasPrefix(t, `\??\`):
		return "", "a network share or device path"
	case strings.HasPrefix(t, `\`):
		return "", "an NT namespace path or a path from the drive root, which envmgr cannot tell apart"
	case len(t) >= 2 && isLetter(t[0]) && t[1] == ':' && (len(t) == 2 || t[2] != '\\'):
		return "", "a drive-relative path"
	case len(t) >= 3 && isLetter(t[0]) && t[1] == ':':
		// absolute
	default:
		t = winJoinPath(dir, t)
	}
	c := winClean(t)
	if !cleanDrivePath(c) {
		return "", "not a plain drive-letter path"
	}
	return c, ""
}

// winClean cleans a drive path lexically ("." and ".." elements, doubled
// separators); ".." never climbs above the drive root.
func winClean(p string) string {
	if len(p) < 2 {
		return p
	}
	rest := path.Clean("/" + strings.ReplaceAll(p[2:], `\`, "/"))
	return p[:2] + strings.ReplaceAll(rest, "/", `\`)
}
