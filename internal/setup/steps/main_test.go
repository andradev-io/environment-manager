package steps

import (
	"os"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
)

// fakeBin is a built fake gopass (internal/secrets/testdata/fakegopass) for
// the tests that check the argv gopass really receives.
var fakeBin resolvetest.FakeGopass

// TestMain replaces the OS credential store with go-keyring's in-memory mock
// before any test runs: the steps take their key lookup and save from the
// fixture, and this makes sure no forgotten path reaches the real store.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(resolvetest.Main(m, &fakeBin))
}
