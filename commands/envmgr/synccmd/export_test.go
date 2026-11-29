package synccmd

import (
	"os"
	"time"

	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// SetStdinModeForTest replaces the terminal check and returns a restore func.
func SetStdinModeForTest(mode func(*os.File) secrets.Mode) func() {
	saved := stdinMode
	stdinMode = mode
	return func() { stdinMode = saved }
}

// SetSelectorHookForTest lets a test change the selector `envmgr sync` runs
// (after the hook set it up) and returns a restore func.
func SetSelectorHookForTest(f func(*selected.Selector)) func() {
	saved := configureSelector
	configureSelector = f
	return func() { configureSelector = saved }
}

// HookSettingsForTest parses the hook settings from env.
func HookSettingsForTest(env map[string]string) (budget time.Duration, resolve bool, warnings []string) {
	hs := readHookSettings(func(k string) string { return env[k] })
	return hs.budget, hs.resolve, hs.warnings
}
