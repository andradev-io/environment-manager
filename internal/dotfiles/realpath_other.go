//go:build !windows

package dotfiles

// finalPath returns where an existing path really is, every link resolved.
func finalPath(p string) (string, error) { return evalSymlinks(p) }

// remoteLink is for Windows, where looking up a network path can open an SMB
// connection; on Unix-like systems a link target "//host/x" is a local path.
func remoteLink(string, func(string) bool) error { return nil }

// checkName refuses names the OS would store or find under another name. On
// Unix-like systems a name is what it says.
func checkName(string) error { return nil }

// checkNameText is the part of checkName that reads nothing from the disk.
func checkNameText(string) error { return nil }

// deviceElement names a device element of p; device names are Windows'.
func deviceElement(string) string { return "" }
