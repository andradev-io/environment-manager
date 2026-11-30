//go:build !windows

package pkgfile

// checkName: on Unix-like systems a name is what it says; devices are
// refused by type (Locate and Read accept regular files only).
func checkName(string) error { return nil }

// checkPath: outside Windows a path such as //host/share is a local path,
// and looking a path up never contacts a network share by itself (a
// network file system is mounted by the person).
func checkPath(string, bool) error { return nil }

// localForm returns p: there is no device form of a local path.
func localForm(p string) string { return p }
