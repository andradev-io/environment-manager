//go:build unix

package secrets

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/andradev-io/environment-manager/internal/execpath"
)

// withTerminalName sets GPG_TTY to the name of the terminal on stdin when the
// user has not set it. age's pinentry-curses needs it, and gopass sets it only
// for GPG.
func withTerminalName(env []string, stdin *os.File) []string {
	if current, _ := execpath.LookupEnv(env, "GPG_TTY"); current != "" {
		return env
	}
	name, ok := terminalName(stdin)
	if !ok {
		return env
	}
	kept := withoutVars(env, func(n string) bool { return n == "GPG_TTY" })
	return append(kept, "GPG_TTY="+name)
}

// terminalName finds the device path of the terminal open on f, without cgo:
// the /proc link where there is one (Linux), else a /dev entry that is the
// same file (macOS, BSD). Every candidate must be the same file as f.
func terminalName(f *os.File) (string, bool) {
	if f == nil || !term.IsTerminal(int(f.Fd())) {
		return "", false
	}
	info, err := f.Stat()
	if err != nil {
		return "", false
	}
	for _, candidate := range terminalCandidates(f) {
		if sameFileAs(candidate, info) {
			return candidate, true
		}
	}
	return "", false
}

func terminalCandidates(f *os.File) []string {
	var candidates []string
	if link, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd()))); err == nil {
		candidates = append(candidates, link)
	}
	candidates = append(candidates, devEntries("/dev/pts", "")...)
	return append(candidates, devEntries("/dev", "tty")...)
}

func devEntries(dir, prefix string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	return paths
}

func sameFileAs(path string, info os.FileInfo) bool {
	candidate, err := os.Stat(path)
	return err == nil && os.SameFile(candidate, info)
}
