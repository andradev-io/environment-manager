package packages

import (
	"errors"
	"path/filepath"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// EnvmgrHome returns the envmgr home directory as the cleaned environment
// (shell.CleanEnviron of environ) gives it: ENVMGR_HOME, else
// <user config dir>/envmgr, where the user config dir is computed the way
// os.UserConfigDir does, but from the cleaned list instead of the process
// environment. So an active profile (perhaps written by a parent machine)
// cannot move where the package file and the dotfiles state are looked for.
//
// It is the same directory profile.DefaultDir gives whenever no active
// profile changed ENVMGR_HOME, APPDATA, XDG_CONFIG_HOME or HOME. A relative
// ENVMGR_HOME is an error (as a relative XDG_CONFIG_HOME is), never a folder
// that depends on the current directory.
func EnvmgrHome(environ []string) (string, error) {
	return envmgrHome(runtime.GOOS, shell.CleanEnviron(environ))
}

func envmgrHome(goos string, env []string) (string, error) {
	sys := execpath.System{GOOS: goos}
	get := func(name string) string {
		v, _ := sys.LookupEnv(env, name)
		return v
	}
	if d := get("ENVMGR_HOME"); d != "" {
		if !sys.IsAbs(d) {
			// A relative value would depend on the current folder, where
			// anyone could have put a package file, approvals or a lock.
			return "", errors.New("ENVMGR_HOME is a relative path, so envmgr has no home directory; set it to an absolute folder")
		}
		return d, nil
	}
	var dir string
	switch goos {
	case "windows":
		dir = get("AppData")
		if dir == "" {
			return "", errors.New("neither ENVMGR_HOME nor APPDATA is set, so envmgr has no home directory")
		}
	case "darwin", "ios":
		dir = get("HOME")
		if dir == "" {
			return "", errors.New("neither ENVMGR_HOME nor HOME is set, so envmgr has no home directory")
		}
		dir = filepath.Join(dir, "Library", "Application Support")
	case "plan9":
		dir = get("home")
		if dir == "" {
			return "", errors.New("neither ENVMGR_HOME nor $home is set, so envmgr has no home directory")
		}
		dir = filepath.Join(dir, "lib")
	default:
		dir = get("XDG_CONFIG_HOME")
		if dir != "" && !filepath.IsAbs(dir) {
			// as os.UserConfigDir: a relative value is an error, not a fallback
			return "", errors.New("XDG_CONFIG_HOME is a relative path, so envmgr has no home directory; set ENVMGR_HOME")
		}
		if dir == "" {
			dir = get("HOME")
			if dir == "" {
				return "", errors.New("neither ENVMGR_HOME, XDG_CONFIG_HOME nor HOME is set, so envmgr has no home directory")
			}
			dir = filepath.Join(dir, ".config")
		}
	}
	return filepath.Join(dir, "envmgr"), nil
}
