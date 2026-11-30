// Package execpath decides which file envmgr would start for a program name:
// it looks the name up in the PATH of a given environment, never in the
// current directory, and on Windows never picks a batch file. It also reads
// variables from "NAME=value" lists the way a child process would see them.
//
// This decides which program receives secrets (gopass) and, later, which
// package manager runs, so the rules are strict:
//
//   - only absolute PATH entries are searched; empty and relative entries are
//     skipped, so the current directory is never searched;
//   - a candidate must be a regular file (a directory, device or reparse point
//     that Go cannot follow does not count); on unix it needs an execute bit;
//   - on Windows only the .com and .exe extensions of PATHEXT are tried (in
//     PATHEXT order; both when PATHEXT has neither), so a .cmd or .bat file,
//     which cmd.exe would run with other quoting rules, is never returned.
//
// The one exception is winget's app execution alias at its fixed path (see
// System.WingetAlias). Nothing in this package starts a process.
package execpath

import (
	"io/fs"
	"os"
	"runtime"
	"strings"
)

// Find looks name up in the PATH of env on this machine. See the package
// documentation for the rules.
func Find(env []string, name string) (string, bool) {
	return Host().Find(env, name)
}

// System is the machine a lookup is made for. The zero value is this machine
// (Host). Tests and simulated machines set GOOS and Stat; paths are then the
// native paths of GOOS (Windows paths for "windows") whatever the host is.
type System struct {
	GOOS string                                 // runtime.GOOS when empty
	Stat func(path string) (fs.FileInfo, error) // os.Stat when nil; must follow symbolic links
	// SkipDir, when set, drops PATH entries before they are searched (WSL
	// drive mounts such as /mnt/c).
	SkipDir func(dir string) bool
}

// Host is this machine: runtime.GOOS and os.Stat.
func Host() System { return System{GOOS: runtime.GOOS, Stat: os.Stat} }

func (s System) goos() string {
	if s.GOOS == "" {
		return runtime.GOOS
	}
	return s.GOOS
}

func (s System) stat(path string) (fs.FileInfo, error) {
	if s.Stat == nil {
		return os.Stat(path)
	}
	return s.Stat(path)
}

func (s System) foldCase() bool { return s.goos() == "windows" }

// LookupEnv returns the last value of name in env, comparing names as the
// system does (ignoring case on Windows).
func (s System) LookupEnv(env []string, name string) (string, bool) {
	return lookupEnv(env, name, s.foldCase())
}

// IsAbs reports whether path is absolute on the system.
func (s System) IsAbs(path string) bool { return s.ops().isAbs(path) }

// Join joins a directory and a name with the system's separator.
func (s System) Join(dir, name string) string { return s.ops().join(dir, name) }

// Find looks name up in the PATH of env, never in the current directory:
// empty, relative and skipped PATH entries are ignored. On Windows only the
// .com and .exe extensions of PATHEXT are tried, so no batch file (run through
// cmd.exe) is ever returned.
func (s System) Find(env []string, name string) (string, bool) {
	ops := s.ops()
	pathValue, _ := s.LookupEnv(env, "PATH")
	for _, dir := range ops.splitList(pathValue) {
		if dir == "" || !ops.isAbs(dir) || (s.SkipDir != nil && s.SkipDir(dir)) {
			continue
		}
		if found, ok := s.firstExecutable(s.executableCandidates(env, ops.join(dir, name))); ok {
			return found, true
		}
	}
	return "", false
}

func (s System) firstExecutable(candidates []string) (string, bool) {
	for _, candidate := range candidates {
		if s.IsExecutable(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func (s System) executableCandidates(env []string, base string) []string {
	if s.goos() != "windows" {
		return []string{base}
	}
	exts := s.windowsExecutableExts(env)
	candidates := make([]string, 0, len(exts))
	for _, ext := range exts {
		candidates = append(candidates, base+ext)
	}
	return candidates
}

func (s System) windowsExecutableExts(env []string) []string {
	pathExt, _ := s.LookupEnv(env, "PATHEXT")
	var exts []string
	for _, ext := range strings.Split(strings.ToLower(pathExt), ";") {
		if (ext == ".com" || ext == ".exe") && !containsName(exts, ext, s.foldCase()) {
			exts = append(exts, ext)
		}
	}
	if len(exts) == 0 {
		return []string{".com", ".exe"}
	}
	return exts
}

// IsExecutable reports whether path is a regular file (after following
// symbolic links) that the system would run: on unix it needs an execute bit.
// The name is not checked: on Windows the caller picks .com or .exe paths.
func (s System) IsExecutable(path string) bool {
	info, err := s.stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return s.goos() == "windows" || info.Mode().Perm()&0o111 != 0
}
