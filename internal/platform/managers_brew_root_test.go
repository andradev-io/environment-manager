package platform

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/pkgid"
)

// Homebrew refuses to run as root outside a container, so envmgr must not
// offer it there.
func TestBrewIsNotUsedAsRoot(t *testing.T) {
	const brew = "/home/linuxbrew/.linuxbrew/bin/brew"
	for _, tc := range []struct {
		name   string
		root   bool
		marker string
		usable bool
	}{
		{"normal user", false, "", true},
		{"root", true, "", false},
		{"root in docker", true, "/.dockerenv", true},
		{"root in podman", true, "/run/.containerenv", true},
	} {
		p := newFakeProbe("linux")
		p.addFile(brew, fakeNode{mode: 0o755, content: "#!"})
		if tc.marker != "" {
			p.addFile(tc.marker, fakeNode{mode: 0o644})
		}
		m := ubuntuMachine()
		m.Privilege.Root = tc.root
		got := find(DetectManagers(m, nil, p), pkgid.Brew)
		if got.Usable != tc.usable {
			t.Errorf("%s: %+v", tc.name, got)
		}
		if !tc.usable && !strings.Contains(got.Why, "root") {
			t.Errorf("%s: why %q", tc.name, got.Why)
		}
	}
}
