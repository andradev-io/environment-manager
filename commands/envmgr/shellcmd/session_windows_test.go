//go:build windows

package shellcmd

import "os/exec"

func detach(*exec.Cmd) {}
