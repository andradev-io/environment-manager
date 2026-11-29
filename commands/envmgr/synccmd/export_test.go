package synccmd

import (
	"os"

	"github.com/andradev-io/environment-manager/internal/secrets"
)

// SetStdinModeForTest replaces the terminal check and returns a restore func.
func SetStdinModeForTest(mode func(*os.File) secrets.Mode) func() {
	saved := stdinMode
	stdinMode = mode
	return func() { stdinMode = saved }
}
