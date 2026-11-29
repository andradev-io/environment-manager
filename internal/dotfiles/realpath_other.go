//go:build !windows

package dotfiles

import "path/filepath"

// finalPath returns where an existing path really is, every link resolved.
func finalPath(p string) (string, error) { return filepath.EvalSymlinks(p) }
