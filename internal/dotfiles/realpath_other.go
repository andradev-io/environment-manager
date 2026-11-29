//go:build !windows

package dotfiles

import "path/filepath"

// finalPath returns where an existing path really is, every link resolved.
func finalPath(p string) (string, error) { return filepath.EvalSymlinks(p) }

// checkName refuses names the OS would store or find under another name. On
// Unix-like systems a name is what it says.
func checkName(string) error { return nil }
