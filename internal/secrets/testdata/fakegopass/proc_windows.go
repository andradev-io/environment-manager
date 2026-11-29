package main

import (
	"os/exec"
	"syscall"
)

func processGroup() int { return 0 }

// hideWindow keeps the grandchild from opening a console window when the fake
// itself runs without one (CREATE_NO_WINDOW).
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}
