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
	real, err := evalSymlinks(p)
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
	if gate(p) != nil {
		return "", false
	}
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

// remoteLink returns an error when p, or where an existing link or junction
// in it leads, is a network (UNC) or device path that allowed does not accept.
// It reads each element from the top down with Lstat and Readlink, which do
// not follow the element itself, so a link to \\host\share is found before
// anything opens it (that would connect to host and may send the user's
// credentials). A link to a local device path (\\?\C:\..., \\?\Volume{...})
// is not followed further here; finalPath resolves it.
func remoteLink(p string, allowed func(string) bool) error {
	return walkLinks(filepath.Clean(p), allowed, 0)
}

func walkLinks(p string, allowed func(string) bool, hops int) error {
	if hops > 63 {
		return fmt.Errorf("%s: too many links", p)
	}
	if isRemotePath(p) && !allowed(p) {
		return fmt.Errorf("%s is a network (UNC) or device path; envmgr does not look such paths up", p)
	}
	vol := filepath.VolumeName(p)
	names := strings.Split(p[len(vol):], `\`)
	cur := vol
	for i, n := range names {
		if n == "" {
			continue
		}
		cur += `\` + n
		fi, err := lstat(cur)
		if err != nil {
			return nil // missing (or unreadable): nothing below it is followed
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			continue
		}
		t, err := readlink(cur)
		if err != nil {
			continue // not a link Go can read (finalPath decides)
		}
		if strings.HasPrefix(t, `\??\`) { // an NT path Go did not translate
			return fmt.Errorf("%s is a link to %s, a device path; envmgr does not follow it", cur, t)
		}
		if isRemotePath(t) {
			if localDevice(t) {
				return nil
			}
			if !allowed(t) {
				return fmt.Errorf("%s is a link to %s, a network (UNC) or device path; envmgr does not follow it", cur, t)
			}
		} else if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(cur), t)
		}
		return walkLinks(filepath.Join(append([]string{t}, names[i+1:]...)...), allowed, hops+1)
	}
	return nil
}

// localDevice reports whether a device path names a local drive or volume.
func localDevice(p string) bool {
	s := strings.ToLower(filepath.ToSlash(p))
	if !strings.HasPrefix(s, "//?/") && !strings.HasPrefix(s, "//./") {
		return false
	}
	s = s[4:]
	return strings.HasPrefix(s, "volume{") || len(s) >= 2 && s[1] == ':' && s[0] >= 'a' && s[0] <= 'z'
}

// reparseIn returns the first element of p that is a link or another reparse
// point (a junction is ModeIrregular since Go 1.23), or "" when there is none.
func reparseIn(p string) string {
	for a := filepath.Clean(p); ; {
		if fi, err := lstat(a); err == nil && fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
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
	if _, err := lstat(p); err != nil {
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
