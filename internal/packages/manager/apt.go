package manager

import (
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// AptPath is the only apt-get envmgr runs (as root, never from PATH).
const AptPath = "/usr/bin/apt-get"

// apt: apt-get install --no-remove [-y] -- <id>
//
// --no-remove makes apt-get abort instead of removing packages. -y is added
// unless Mode.Ask.
type apt struct{}

func (apt) Name() pkgid.Manager { return pkgid.Apt }
func (apt) NeedsRoot() bool     { return true }

func (d apt) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkFixedPath(pkgid.Apt, info.Path, AptPath); err != nil {
		return Command{}, err
	}
	if err := checkAptSuffix(s.ID); err != nil {
		return Command{}, err
	}
	args := []string{"install", "--no-remove"}
	if !mode.Ask {
		args = append(args, "-y")
	}
	args = append(args, "--", s.ID)
	return Command{Path: AptPath, Args: args, Elevate: d.NeedsRoot()}, nil
}

// checkAptSuffix refuses an id ending in '-' or '+' (settlement S5):
// apt-get reads them as "remove" and "install" suffixes. pkgid refuses them
// too; the driver checks again so that the rule does not depend on it.
func checkAptSuffix(id string) error {
	if strings.HasSuffix(id, "-") || strings.HasSuffix(id, "+") {
		return unsafe("apt id %s ends in '-' or '+', which apt-get reads as a remove or install suffix", quote(id))
	}
	return nil
}
