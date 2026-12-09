package service

import (
	"fmt"
	"os"
	"path/filepath"
)

// HomeFlag is the flag of `envmgr parent serve` and `envmgr agent run` that
// names the envmgr home. An installed service passes it instead of setting
// ENVMGR_HOME: a Windows scheduled task cannot carry an environment variable,
// so every platform and mode uses the flag the same way.
const HomeFlag = "home"

// HomeFlagUsage is the help text of HomeFlag.
const HomeFlagUsage = "envmgr home directory (default: $ENVMGR_HOME, else <user config dir>/envmgr)"

// homeEnv is the variable that names the envmgr home (profile.DefaultDir).
const homeEnv = "ENVMGR_HOME"

// HomeFromEnv returns the home an installed service must run with:
// ENVMGR_HOME made absolute, since the service starts in another folder, or ""
// when it is unset, which leaves the service on the default home.
func HomeFromEnv() (string, error) {
	home := os.Getenv(homeEnv)
	if home == "" {
		return "", nil
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf("%s %q: %w", homeEnv, home, err)
	}
	return abs, nil
}

// UseHome makes home, when it is not empty, the envmgr home of this process:
// it sets ENVMGR_HOME to it, made absolute. `parent serve` and `agent run`
// call it before anything reads the home, so the hub state, the agent binding,
// the profile store and every other folder under the home follow --home.
func UseHome(home string) error {
	if home == "" {
		return nil
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return fmt.Errorf("--%s %q: %w", HomeFlag, home, err)
	}
	return os.Setenv(homeEnv, abs)
}

// command returns the arguments the service runs the binary with: Args, then
// --home and Home when Home is set.
func (c Config) command() []string {
	args := append([]string(nil), c.Args...)
	if c.Home != "" {
		args = append(args, "--"+HomeFlag, c.Home)
	}
	return args
}
