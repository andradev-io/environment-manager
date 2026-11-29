package resolve

import (
	"os"
	"testing"

	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) {
	// The signal helper (signals_unix_test.go) is a child of this binary and
	// never runs gopass: do not build the fake again for it.
	if os.Getenv("ENVMGR_RESOLVE_SIGNAL_HELPER") != "" {
		os.Exit(m.Run())
	}
	os.Exit(resolvetest.Main(m, &fakeGopass))
}
