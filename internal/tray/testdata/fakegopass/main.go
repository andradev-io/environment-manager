// Command fakegopass stands in for gopass in the tray tests. It reads nothing
// and only records that it was started: it appends its arguments as one line
// to calls.log next to its own executable (no environment needed, so a
// cleaned environment still records), then exits 1.
package main

import (
	"os"
	"path/filepath"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), "calls.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	_, _ = f.WriteString(strings.Join(os.Args[1:], " ") + "\n")
	_ = f.Close()
	os.Exit(1)
}
