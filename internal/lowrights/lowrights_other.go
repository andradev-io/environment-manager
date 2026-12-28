//go:build !windows

// Package lowrights starts a program with the user's normal rights from a
// process that runs as administrator (Windows only).
package lowrights

import (
	"errors"
	"os/exec"
)

// Available reports whether this process has administrator rights that Command
// can leave out. Only Windows has such a split of one user's rights.
func Available() bool { return false }

// Command is not available here.
func Command(string, ...string) (*exec.Cmd, func(), error) {
	return nil, nil, errors.New("only Windows can start a program with fewer rights of the same user")
}
