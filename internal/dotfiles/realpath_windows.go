package dotfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// finalPath returns where an existing path really is. filepath.EvalSymlinks
// does not follow directory junctions (Go 1.23 and later; it even fails on a
// junction followed by more names), so the system is asked for the final path
// of an open handle, which resolves symlinks, junctions and short (8.3) names
// anywhere in the path. When the path cannot be opened, EvalSymlinks' answer
// is used only if no element of it is still a link or another reparse point
// (a junction): one that cannot be opened leads nowhere, or somewhere
// envmgr cannot see, and is refused.
func finalPath(p string) (string, error) {
	if s, ok := handlePath(p); ok {
		return s, nil
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	if s, ok := handlePath(real); ok {
		return s, nil
	}
	if r := reparseIn(real); r != "" {
		return "", fmt.Errorf("%s is a link or junction that cannot be followed", r)
	}
	return real, nil // cannot be opened (access), but holds no link: what EvalSymlinks found is where it is
}

// handlePath opens p (following every link and junction) and asks for the
// final path of the handle; ok is false when either fails.
func handlePath(p string) (string, bool) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", false
	}
	h, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // 0: normalized name, drive letter
		if err != nil {
			return "", false
		}
		if int(n) < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]uint16, n+1)
	}
	s := windows.UTF16ToString(buf)
	switch {
	case strings.HasPrefix(s, `\\?\UNC\`):
		s = `\\` + s[len(`\\?\UNC\`):]
	case strings.HasPrefix(s, `\\?\`):
		s = s[len(`\\?\`):]
	}
	return s, true
}

// reparseIn returns the first element of p that is a link or another reparse
// point (a junction is ModeIrregular since Go 1.23), or "" when there is none.
func reparseIn(p string) string {
	for a := filepath.Clean(p); ; {
		if fi, err := os.Lstat(a); err == nil && fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return a
		}
		up := filepath.Dir(a)
		if up == a {
			return ""
		}
		a = up
	}
}

// checkName refuses a destination that Windows would find or store under
// another name, so that it cannot stand for a folder the rules protect:
// elements ending in a dot or a space (Windows drops them: "home." is
// "home"), alternate data streams (":"), wildcard and other invalid
// characters, and an existing last element written as its 8.3 short name
// (or any other alias of its real name).
func checkName(dest string) error {
	p := filepath.Clean(dest)
	for _, e := range strings.Split(p[len(filepath.VolumeName(p)):], `\`) {
		if e == "" || e == "." || e == ".." {
			continue
		}
		if strings.HasSuffix(e, ".") || strings.HasSuffix(e, " ") {
			return fmt.Errorf("name %q ends with a dot or a space, which Windows drops; write the name without it", e)
		}
		if strings.ContainsAny(e, `:*?"<>|`) {
			return fmt.Errorf("name %q holds a character Windows does not allow in names (or a data stream)", e)
		}
	}
	if _, err := os.Lstat(p); err != nil {
		return nil // nothing there: the name is created as written
	}
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return fmt.Errorf("cannot read the real name of %s: %w", p, err)
	}
	windows.FindClose(h)
	if real := windows.UTF16ToString(data.FileName[:]); !strings.EqualFold(real, filepath.Base(p)) {
		return fmt.Errorf("%s is another name (a short 8.3 name) for %q; write the full name", filepath.Base(p), real)
	}
	return nil
}
