//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

func processGroup() int { return syscall.Getpgrp() }

func hideWindow(*exec.Cmd) {}
