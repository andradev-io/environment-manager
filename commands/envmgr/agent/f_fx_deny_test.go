package agent

// Admin panel phase F, section 2 and section 12 group 3 (fix round FX-C):
// `envmgr agent deny packages` against a parent that revoked this machine
// still says that the waiting package requests could not be cancelled. The
// parent is a fake over pinned TLS (httptest), the agent folder and every
// home folder temp folders.

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	remote "github.com/andradev-io/environment-manager/internal/remote"
)

// isolateHomes points ENVMGR_HOME and every home and config folder at temp
// folders.
func isolateHomes(t *testing.T) {
	t.Helper()
	for _, k := range []string{"ENVMGR_HOME", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(k, t.TempDir())
	}
}

// A parent that answers 401 (it revoked this machine) and a request store
// that cannot be changed: deny reports both, the revocation and the requests
// that were not cancelled, after the allowance is gone. With a store that
// works, the revocation alone is returned (the control).
func TestDenyPackagesRevokedStillReportsTheCancelFailure(t *testing.T) {
	isolateHomes(t)
	p := newFakeParent(t)
	p.set(func(p *fakeParent) { p.capsStatus = http.StatusUnauthorized })

	b := p.binding("hub")
	b.Allowed = []remote.LocalAllowance{{Cap: remote.CapPackages, Since: time.Now().Add(-time.Hour).UTC()}}
	dir := bound(t, b)
	if err := os.WriteFile(filepath.Join(dir, pkgrequest.StoreFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "packages")
	if !errors.Is(err, remote.ErrRevoked) {
		t.Fatalf("deny: %v, want the revocation", err)
	}
	if !strings.Contains(err.Error(), "the packages allowance was removed, but the waiting package requests could not be cancelled") {
		t.Fatalf("deny dropped the cancel failure: %v", err)
	}
	if loadBound(t, dir).Allows(remote.CapPackages) || !strings.Contains(errOut, "Denied: the local packages allowance was removed") {
		t.Fatalf("the allowance stands: %q", errOut)
	}
	if got := p.announced(); len(got) != 1 || got[0].Cap != remote.CapPackages || got[0].Allowed {
		t.Fatalf("announces %+v", got)
	}

	// The control: the same revocation with a working store is the
	// revocation only, and the waiting request is cancelled.
	b2 := p.binding("hub")
	b2.Allowed = []remote.LocalAllowance{{Cap: remote.CapPackages, Since: time.Now().Add(-time.Hour).UTC()}}
	dir2 := bound(t, b2)
	reqs := storeRequests(t, dir2, b2, pkgrequest.StateAwaitingApproval)
	_, errOut, err = run(t, (&fakeTTY{}).deps(dir2), "agent", "deny", "packages")
	if !errors.Is(err, remote.ErrRevoked) || err.Error() != remote.ErrRevoked.Error() {
		t.Fatalf("control: %v", err)
	}
	if got := reqs.state(pkgrequest.StateAwaitingApproval); got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonGrantRemoved {
		t.Fatalf("control: the request is %s/%s", got.State, got.Reason)
	}
	if !strings.Contains(errOut, "Cancelled 1 waiting package request (grant_removed).") {
		t.Fatalf("control: %q", errOut)
	}
}
