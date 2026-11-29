package tui

import "os"

// interruptSelf ends the process the way Ctrl-C ends a console program
// (STATUS_CONTROL_C_EXIT).
func interruptSelf() {
	var ctrlC uint32 = 0xC000013A
	os.Exit(int(ctrlC))
}
