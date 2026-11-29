// Command fakepinentry stands in for a pinentry program in the real-gopass
// test. It records that it was started in a "pinentry-started" file next to
// its executable and exits at once, so a prompt can be detected without ever
// blocking.
package main

import (
	"os"
	"path/filepath"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	marker := filepath.Join(filepath.Dir(exe), "pinentry-started")
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.WriteString("started\n")
		_ = f.Close()
	}
	os.Exit(1)
}
