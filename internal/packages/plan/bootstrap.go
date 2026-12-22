package plan

import (
	"fmt"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Bootstrap: when packages need nix and nix is not there, the plan installs
// nix first, with the machine's own apt (Debian and Ubuntu ship it as
// nix-bin). Nothing is downloaded from the internet and no installer script
// runs. The step is an ordinary entry: shown, asked, run through apt like any
// other, never from a parent, the tray or the hook.
//
// brew is never bootstrapped: its installer is a downloaded script, and
// Homebrew refuses to run as root.

// nixBootstrapIDs are the apt packages that make nix usable: the program and
// the daemon a normal user needs to write the store.
var nixBootstrapIDs = []struct{ name, id string }{
	{"nix", "nix-bin"},
	{"nix-setup-systemd", "nix-setup-systemd"},
}

// nixPath is where Debian's nix-bin puts the program.
const nixPath = "/usr/bin/nix"

// bootstrapInput returns in with nix shown as usable-after-install, when
// nix can be installed first. It changes nothing else.
func bootstrapInput(in Input) (Input, bool) {
	if !in.Bootstrap || in.Machine.OS != "linux" {
		return in, false
	}
	nixAt, aptOK := -1, false
	for i, m := range in.Managers {
		switch m.Manager {
		case pkgid.Nix:
			if !m.Usable && m.HowTo != "" {
				nixAt = i
			}
		case pkgid.Apt:
			aptOK = usable(m)
		}
	}
	if nixAt < 0 || !aptOK {
		return in, false
	}
	out := in
	out.Managers = append([]platform.ManagerInfo(nil), in.Managers...)
	out.Managers[nixAt] = platform.ManagerInfo{
		Manager: pkgid.Nix, Path: nixPath, Usable: true, Pending: true,
		Why: "installed first, with apt",
	}
	return out, true
}

// usesPending reports whether an install entry goes through a manager the
// plan installs first.
func (p Plan) usesPending() bool {
	for _, e := range p.Entries {
		if e.Status != Install {
			continue
		}
		for _, m := range p.Managers {
			if m.Pending && m.Manager == e.Manager {
				return true
			}
		}
	}
	return false
}

// bootstrapEntries are the apt entries that install nix, in order.
func bootstrapEntries(in Input) ([]Entry, error) {
	var apt platform.ManagerInfo
	for _, m := range in.Managers {
		if m.Manager == pkgid.Apt {
			apt = m
		}
	}
	d, err := manager.For(pkgid.Apt, in.Drivers)
	if err != nil {
		return nil, fmt.Errorf("%w: bootstrap: %v", ErrInvalidInput, err)
	}
	var out []Entry
	for _, n := range nixBootstrapIDs {
		cmd, err := d.Install(apt, catalog.Source{ID: n.id}, in.Mode)
		if err != nil {
			return nil, fmt.Errorf("%w: bootstrap %s: %v", ErrInvalidInput, n.name, err)
		}
		out = append(out, Entry{
			Name: n.name, Status: Install, Manager: pkgid.Apt, ID: n.id, Source: SourceBootstrap,
			Reason: "installed first: packages below need nix",
			Action: &Action{Kind: ActionCommand, Command: &cmd},
		})
	}
	return out, nil
}
