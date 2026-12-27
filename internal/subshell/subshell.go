// Package subshell prepares the interactive child shell of "envmgr shell": it
// picks the shell program, builds the child's environment and writes the
// startup code that puts the profile's values back after the user's own
// startup files. It starts no process.
//
// Values travel only in the child's environment. A variable the profile sets
// is there twice, under its name and as ENVMGR_SHELL_SET_<NAME> (its shadow):
// the startup files may change the first, the init code sets it again from the
// second and removes the shadow. The init code, which is written to a file or
// a command line, holds only variable names.
package subshell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// Child is a shell ready to be started.
type Child struct {
	Path string
	Args []string // without the program name
	Env  []string // complete environment
	// Dir is the private temporary folder with the startup files, "" when
	// the shell needs none. The caller removes it (Cleanup).
	Dir string
}

// Cleanup removes the temporary folder. The init code normally removed it
// already.
func (c Child) Cleanup() {
	if c.Dir != "" {
		_ = os.RemoveAll(c.Dir)
	}
}

// Prepare builds the child: environ with ops applied (shell.UseOps), and the
// startup files its shell needs in a new private folder.
func Prepare(c Choice, environ []string, ops []shell.Op) (Child, error) {
	fold := runtime.GOOS == "windows"
	env, names, err := childEnviron(environ, ops, c.Kind != shell.Cmd, fold)
	if err != nil {
		return Child{}, err
	}
	child := Child{Path: c.Path, Env: env}
	l, err := launchFor(c.Kind, names, runtime.GOOS)
	if err != nil {
		return Child{}, err
	}
	if len(l.files) == 0 {
		child.Args = l.args("")
		return child, nil
	}
	// MkdirTemp creates the folder with mode 0700.
	if child.Dir, err = os.MkdirTemp("", "envmgr-shell-"); err != nil {
		return Child{}, fmt.Errorf("temporary startup folder: %w", err)
	}
	for name, code := range l.files {
		if err := os.WriteFile(filepath.Join(child.Dir, name), []byte(code), 0o600); err != nil {
			child.Cleanup()
			return Child{}, fmt.Errorf("temporary startup file: %w", err)
		}
	}
	// bash and zsh for Windows (Git Bash, MSYS2) want forward slashes.
	dir := filepath.ToSlash(child.Dir)
	child.Args = l.args(dir)
	if c.Kind == shell.Zsh {
		child.Env = zshEnviron(child.Env, dir, fold)
	}
	return child, nil
}
