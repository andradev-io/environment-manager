package prompt

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// secretSignals end a hidden read (Ctrl-C, Ctrl-Break; Go reports both as
// os.Interrupt).
var secretSignals = []os.Signal{os.Interrupt}

func canHide(f *os.File) error {
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(f.Fd()), &mode); err != nil {
		return fmt.Errorf("%w: the input is not a console", ErrCannotHide)
	}
	return nil
}

// hideInput turns console echo off and keeps line input and Ctrl-C
// processing on. The console mode belongs to the console, not to this
// process, so the returned function must run on every way out (see
// SecretReader.Restore).
func hideInput(f *os.File) (func() error, error) {
	h := windows.Handle(f.Fd())
	var old uint32
	if err := windows.GetConsoleMode(h, &old); err != nil {
		return nil, err
	}
	mode := old&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_LINE_INPUT
	if err := windows.SetConsoleMode(h, mode); err != nil {
		return nil, err
	}
	return func() error { return windows.SetConsoleMode(h, old) }, nil
}
