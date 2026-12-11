package install

import (
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

var nixMissing = platform.ManagerInfo{Manager: pkgid.Nix, Why: "nix not found", HowTo: "https://nixos.org/download/"}

func bootstrapReq(n ...string) packages.Request {
	return packages.Request{Names: n, Bootstrap: true}
}

// A package that only nix has: apt installs nix first, then nix installs it.
func TestBootstrapInstallsNixFirst(t *testing.T) {
	w := newWorld(t, asRoot(debian), []platform.ManagerInfo{aptInfo, nixMissing})
	w.m.known[key(pkgid.Apt, "nix-bin")] = true
	w.m.known[key(pkgid.Apt, "nix-setup-systemd")] = true
	w.m.known[key(pkgid.Nix, "zellij")] = true
	p := w.prepare(bootstrapReq("zellij"), Options{})
	want := []string{
		"/usr/bin/apt-get install --no-remove -y -- nix-bin",
		"/usr/bin/apt-get install --no-remove -y -- nix-setup-systemd",
	}
	got := argvs(p)
	if len(got) != 3 || !slices.Equal(got[:2], want) || !strings.Contains(got[2], "profile install nixpkgs#zellij") {
		t.Fatalf("steps %q", got)
	}
	// Nothing asked nix about a package before nix existed.
	if strings.Contains(w.m.eventLog(), "query /usr/bin/nix") {
		t.Errorf("nix was queried while planning:\n%s", w.m.eventLog())
	}
	rep := w.run(p)
	for _, name := range []string{"nix", "nix-setup-systemd", "zellij"} {
		if it := itemOf(t, rep.Items, name); it.Outcome != Installed {
			t.Errorf("%s: %+v", name, it)
		}
	}
}

// Without the opt-in a nix-only package stays blocked.
func TestNoBootstrapWithoutOptIn(t *testing.T) {
	w := newWorld(t, asRoot(debian), []platform.ManagerInfo{aptInfo, nixMissing})
	p := w.prepare(names("zellij"), Options{})
	if got := argvs(p); len(got) != 0 {
		t.Fatalf("steps %q", got)
	}
}
