package proc

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// checkSpec refuses what would let exec pick a program or an environment the
// caller did not name:
//   - a relative Path (exec would search PATH or the working directory);
//   - a nil Env (a nil exec.Cmd.Env silently inherits envmgr's environment);
//   - on Windows, anything but an .exe: a .cmd or .bat runs through cmd.exe,
//     whose argument parsing cannot be made safe, cmd.exe itself is refused
//     for the same reason, and a path without an extension (or with one
//     PATHEXT does not list) makes exec try PATHEXT extensions, which can
//     find a batch file next to it.
func checkSpec(s Spec) error {
	if s.Path == "" {
		return fmt.Errorf("%w: no program path", ErrInvalidSpec)
	}
	if !filepath.IsAbs(s.Path) {
		return fmt.Errorf("%w: %q is not an absolute path", ErrInvalidSpec, s.Path)
	}
	if s.Env == nil {
		return fmt.Errorf("%w: %s: no environment given (nil would inherit envmgr's)", ErrInvalidSpec, s.Path)
	}
	if runtime.GOOS == "windows" {
		return checkWindowsPath(s.Path, os.Getenv("PATHEXT"))
	}
	return nil
}

func checkWindowsPath(path, pathext string) error {
	// Split on both separators so the rule is the same whatever GOOS the
	// tests run on.
	base := strings.ToLower(path[strings.LastIndexAny(path, `\/`)+1:])
	ext := ""
	if i := strings.LastIndexByte(base, '.'); i >= 0 {
		ext = base[i:]
	}
	switch {
	case base == "cmd.exe":
		return fmt.Errorf("%w: %s: cmd.exe is never run", ErrInvalidSpec, path)
	case ext == ".cmd" || ext == ".bat":
		return fmt.Errorf("%w: %s: batch files are never run", ErrInvalidSpec, path)
	case ext != ".exe":
		return fmt.Errorf("%w: %s: only .exe programs are run", ErrInvalidSpec, path)
	case !pathextLists(pathext, ".exe"):
		return fmt.Errorf("%w: %s: PATHEXT does not list .exe, so the program could resolve to another file", ErrInvalidSpec, path)
	}
	return nil
}

// pathextLists reports whether exec (os/exec lp_windows.go) takes a path with
// ext as already resolved: an empty PATHEXT means its default list, which
// has .exe; entries without a leading dot get one.
func pathextLists(pathext, ext string) bool {
	if pathext == "" {
		return true
	}
	for _, e := range strings.Split(pathext, ";") {
		if e == "" {
			continue
		}
		if e[0] != '.' {
			e = "." + e
		}
		if strings.EqualFold(e, ext) {
			return true
		}
	}
	return false
}
