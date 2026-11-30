package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// PacmanPath is the only pacman envmgr runs (as root, never from PATH).
const PacmanPath = "/usr/bin/pacman"

// pacman: pacman -S --needed [--noconfirm] -- <id>
//
// Never -Sy (a partial upgrade). --noconfirm may also accept a repository
// signing key, so it is added only with Mode.AcceptRepoKeys and never with
// Mode.Ask.
type pacman struct{}

func (pacman) Name() pkgid.Manager { return pkgid.Pacman }
func (pacman) NeedsRoot() bool     { return true }

func (d pacman) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkFixedPath(pkgid.Pacman, info.Path, PacmanPath); err != nil {
		return Command{}, err
	}
	args := []string{"-S", "--needed"}
	if mode.AcceptRepoKeys && !mode.Ask {
		args = append(args, "--noconfirm")
	}
	args = append(args, "--", s.ID)
	return Command{Path: PacmanPath, Args: args, Elevate: d.NeedsRoot(), Notes: repoKeyNotes(mode)}, nil
}
