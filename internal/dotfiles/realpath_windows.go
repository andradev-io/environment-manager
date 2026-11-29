package dotfiles

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// finalPath returns where an existing path really is. filepath.EvalSymlinks
// does not follow directory junctions (Go 1.23 and later), so the system is
// asked for the final path of an open handle, which resolves symlinks,
// junctions and short (8.3) names.
func finalPath(p string) (string, error) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(real)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return real, nil // cannot open it: keep what EvalSymlinks found
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // 0: normalized name, drive letter
		if err != nil {
			return real, nil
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
	return s, nil
}
