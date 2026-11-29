package plan

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// A via from the request (--via, no package file) is not blamed on a file,
// and gets no os: hint (there is no item to limit).
func TestViaFromTheRequestIsNotTheFile(t *testing.T) {
	c := pkgs(tool)
	mac := platform.Machine{OS: "darwin", Arch: "arm64"}
	mgrs := []platform.ManagerInfo{usableInfo(pkgid.Brew, "/opt/homebrew/bin/brew")}
	it := pkgfile.Item{Name: "tool", Via: pkgid.Apt}
	e := entry(t, mustBuild(t, Input{Items: []pkgfile.Item{it}, Catalog: c, Machine: mac, Managers: mgrs}), "tool")
	if e.Status != Blocked || e.Reason != "via apt was chosen, but apt cannot be used on darwin" {
		t.Fatalf("%s %q", e.Status, e.Reason)
	}
	it.Line = 3
	in := Input{File: privateFile(nil, it), Items: []pkgfile.Item{it}, Catalog: c, Machine: mac, Managers: mgrs}
	if e := entry(t, mustBuild(t, in), "tool"); !strings.HasPrefix(e.Reason, "the file says via apt, but apt cannot be used on darwin") {
		t.Fatalf("file item: %q", e.Reason)
	}
}
