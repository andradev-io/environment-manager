//go:build !windows

package subshell

// parentProgram is only used on Windows; elsewhere $SHELL names the shell.
func parentProgram() string { return "" }
