package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// winget: winget install --id <id> --exact --source winget --no-upgrade,
// plus --silent --disable-interactivity when Mode.Unattended, plus
// --accept-package-agreements --accept-source-agreements only with
// Mode.AcceptAgreements.
type winget struct{}

func (winget) Name() pkgid.Manager { return pkgid.Winget }
func (winget) NeedsRoot() bool     { return false }

// NoteWingetUAC is shown with every winget install.
const NoteWingetUAC = "Windows may ask for administrator permission"

func (d winget) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkWindowsPath(pkgid.Winget, info.Path, "winget.exe"); err != nil {
		return Command{}, err
	}
	args := []string{"install", "--id", s.ID, "--exact", "--source", "winget", "--no-upgrade"}
	if mode.Unattended {
		args = append(args, "--silent", "--disable-interactivity")
	}
	if mode.AcceptAgreements {
		args = append(args, "--accept-package-agreements", "--accept-source-agreements")
	}
	return Command{Path: info.Path, Args: args, Elevate: d.NeedsRoot(), Notes: []string{NoteWingetUAC}}, nil
}
