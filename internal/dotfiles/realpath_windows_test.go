package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// RealPath follows junctions (EvalSymlinks does not), joins missing names,
// and refuses a link to the network before anything opens it.
func TestRealPathFollowsJunctionsAndRefusesNetworkLinks(t *testing.T) {
	w := newWorld(t)
	outside := filepath.Join(w.root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	j := filepath.Join(w.home, "Documents", "PowerShell")
	junction(t, j, outside)
	got, err := RealPath(filepath.Join(j, "profile.ps1"), nil)
	if err != nil || !strings.EqualFold(got, filepath.Join(outside, "profile.ps1")) {
		t.Errorf("through a junction: %q %v", got, err)
	}
	got, err = RealPath(filepath.Join(j, "a", "b"), nil)
	if err != nil || !strings.EqualFold(got, filepath.Join(outside, "a", "b")) {
		t.Errorf("missing names below a junction: %q %v", got, err)
	}
	if ev, err := filepath.EvalSymlinks(filepath.Join(j)); err == nil && !strings.EqualFold(ev, j) {
		t.Logf("EvalSymlinks follows junctions here (%s)", ev)
	}

	fakeLinks(t, map[string]string{filepath.Join(w.home, "net"): `\\127.0.0.1\share`})
	hits := noRemoteLookups(t)
	if _, err := RealPath(filepath.Join(w.home, "net", "x"), nil); err == nil || !strings.Contains(err.Error(), `\\127.0.0.1\share`) {
		t.Errorf("a link to the network: %v", err)
	}
	if _, err := RealPath(`\??\UNC\127.0.0.1\share\x`, nil); err == nil {
		t.Error("an NT path accepted")
	}
	if _, err := RealPath(filepath.Join(w.home, "NUL"), nil); err == nil {
		t.Error("a device name accepted")
	}
	if len(*hits) > 0 {
		t.Errorf("looked up network paths: %q", *hits)
	}
	if !AllowInside(`\\127.0.0.1\share\me`)(`\\127.0.0.1\share\me\x`) || AllowInside(`\\127.0.0.1\share\me`)(`\\127.0.0.1\share\x`) {
		t.Error("AllowInside")
	}
}
