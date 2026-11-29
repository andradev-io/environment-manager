package prompt

import (
	"fmt"
	"os"
	"unsafe"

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

// hiddenLineLimit: a hidden answer this long may have been cut by the
// console's line input (not measured on a real console; the Linux value).
const hiddenLineLimit = 4095

var procPeekConsoleInputW = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekConsoleInputW")

// inputRecord is INPUT_RECORD with its KEY_EVENT_RECORD member (20 bytes).
type inputRecord struct {
	eventType       uint16
	_               uint16
	keyDown         int32
	repeatCount     uint16
	virtualKeyCode  uint16
	virtualScanCode uint16
	unicodeChar     uint16
	controlKeyState uint32
}

// discardInput throws away the console's queued input events (keys typed or
// pasted before the hidden prompt; the console echoes only what a read
// takes, so they were not shown) and returns how many typed characters
// were among them. Not a console: nothing is touched.
func discardInput(f *os.File) (int, error) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return 0, nil
	}
	n := typedEvents(h)
	return n, windows.FlushConsoleInputBuffer(h)
}

// typedEvents counts the key presses holding a character in the console's
// input queue, without taking them.
func typedEvents(h windows.Handle) int {
	var count uint32
	if windows.GetNumberOfConsoleInputEvents(h, &count) != nil || count == 0 {
		return 0
	}
	recs := make([]inputRecord, count)
	var read uint32
	ok, _, _ := procPeekConsoleInputW.Call(uintptr(h), uintptr(unsafe.Pointer(&recs[0])), uintptr(count), uintptr(unsafe.Pointer(&read)))
	if ok == 0 {
		return int(count) // something is queued; it is thrown away anyway
	}
	n := 0
	for _, r := range recs[:read] {
		if r.eventType == windows.KEY_EVENT && r.keyDown != 0 && r.unicodeChar != 0 {
			n++
		}
	}
	return n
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
