package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// flatpak: flatpak install --user|--system [-y] [--noninteractive] flathub <id>
//
// The scope is where the flathub remote is configured (ManagerInfo,
// user first). -y unless Mode.Ask; --noninteractive only when
// Mode.Unattended. The remote is always flathub; envmgr never adds it.
type flatpak struct{}

func (flatpak) Name() pkgid.Manager { return pkgid.Flatpak }
func (flatpak) NeedsRoot() bool     { return false }

// NoteFlatpakSystem is shown with system-wide installs.
const NoteFlatpakSystem = "a system-wide install may ask for your password itself"

func (d flatpak) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkUnixPath(pkgid.Flatpak, info.Path, "flatpak"); err != nil {
		return Command{}, err
	}
	var scope string
	var notes []string
	switch info.FlatpakScope {
	case "user":
		scope = "--user"
	case "system":
		scope = "--system"
		notes = []string{NoteFlatpakSystem}
	default:
		return Command{}, unsafe("flatpak scope %s is neither user nor system", quote(info.FlatpakScope))
	}
	args := []string{"install", scope}
	if !mode.Ask {
		args = append(args, "-y")
	}
	if mode.Unattended {
		args = append(args, "--noninteractive")
	}
	args = append(args, "flathub", s.ID)
	return Command{Path: info.Path, Args: args, Elevate: d.NeedsRoot(), Notes: notes}, nil
}
