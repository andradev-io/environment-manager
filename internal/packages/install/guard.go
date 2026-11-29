package install

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// forbiddenVerbs are the words no argv may hold (phase 5 plan, section 6:
// removing a name never uninstalls, and envmgr never upgrades).
var forbiddenVerbs = map[string]bool{
	"remove": true, "uninstall": true, "upgrade": true, "purge": true, "autoremove": true,
	"autopurge": true, "dist-upgrade": true, "full-upgrade": true, "erase": true,
	"reinstall": true, "downgrade": true, "--remove": true, "--uninstall": true, "--upgrade": true,
	"--allowerasing": true, "--force-remove": true,
}

// checkArgv refuses a command line that could remove or upgrade something,
// or that holds text not safe for a terminal. Every step passes it when it is
// built and again just before it runs.
func checkArgv(argv, env []string) error {
	if len(argv) == 0 {
		return errors.New("an empty command line")
	}
	for _, a := range append(append([]string(nil), env...), argv...) {
		if a == "" || packages.Safe(a) != a {
			return fmt.Errorf("the command line holds %s, which is not plain text", displayArg(a))
		}
	}
	for _, a := range argv[1:] {
		l := strings.ToLower(a)
		if forbiddenVerbs[l] {
			return fmt.Errorf("the command line holds %s, and envmgr never removes or upgrades a package", displayArg(a))
		}
		// pacman's remove operation (-R, -Rns, ...) and system upgrades
		// (-Su, -Syu, -Sy).
		if len(a) >= 2 && a[0] == '-' && a[1] != '-' {
			if strings.ContainsRune(a, 'R') || (strings.HasPrefix(a, "-S") && strings.ContainsAny(a[2:], "uy")) {
				return fmt.Errorf("the command line holds %s, and envmgr never removes or upgrades a package", displayArg(a))
			}
		}
	}
	return nil
}

// sudoTargets are the only programs envmgr runs through sudo.
var sudoTargets = map[string]bool{manager.AptPath: true, manager.DnfPath: true, manager.PacmanPath: true}

// windowsFiles guards the file access the Windows queries get (scoop's app
// folders, choco's package folder): only plain drive-letter paths, on a
// drive the system does not report as remote, so no query contacts a share.
// A probe that cannot describe drives refuses every path.
type windowsFiles struct {
	inner platform.Probe
	seen  map[byte]error
}

func newWindowsFiles(p platform.Probe) *windowsFiles {
	return &windowsFiles{inner: p, seen: map[byte]error{}}
}

var errFileRefused = errors.New("envmgr does not look at this path")

func (w *windowsFiles) admit(p string) error {
	if len(p) < 3 || !isLetter(p[0]) || p[1] != ':' || p[2] != '\\' || strings.ContainsAny(p, `"/*?<>|`) ||
		strings.Contains(p[2:], ":") || strings.Contains(p, `\..`) || packages.Safe(p) != p {
		return errFileRefused
	}
	l := upper(p[0])
	if err, ok := w.seen[l]; ok {
		return err
	}
	dp, ok := w.inner.(platform.DriveProbe)
	var err error
	if !ok {
		err = errFileRefused
	} else {
		info, derr := dp.Drive(l)
		err = platform.CheckDrive(l, info, derr)
	}
	w.seen[l] = err
	return err
}

func (w *windowsFiles) Stat(p string) (fs.FileInfo, error) {
	if err := w.admit(p); err != nil {
		return nil, &fs.PathError{Op: "stat", Path: p, Err: err}
	}
	return w.inner.Stat(p)
}

func (w *windowsFiles) ReadDir(p string) ([]fs.DirEntry, error) {
	if err := w.admit(p); err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: p, Err: err}
	}
	return w.inner.ReadDir(p)
}

func (w *windowsFiles) ReadFile(p string) ([]byte, error) {
	if err := w.admit(p); err != nil {
		return nil, &fs.PathError{Op: "read", Path: p, Err: err}
	}
	return w.inner.ReadFile(p)
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func upper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 'a' + 'A'
	}
	return c
}
