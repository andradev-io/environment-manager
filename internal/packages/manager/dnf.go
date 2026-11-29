package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// DnfPath is the only dnf envmgr runs (as root, never from PATH).
const DnfPath = "/usr/bin/dnf"

// dnf: dnf install [-y] -- <id>
//
// -y may also accept a repository signing key, so it is added only with
// Mode.AcceptRepoKeys (attended or not) and never with Mode.Ask. Never
// --allowerasing.
type dnf struct{}

func (dnf) Name() pkgid.Manager { return pkgid.Dnf }
func (dnf) NeedsRoot() bool     { return true }

func (d dnf) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkFixedPath(pkgid.Dnf, info.Path, DnfPath); err != nil {
		return Command{}, err
	}
	args := []string{"install"}
	if mode.AcceptRepoKeys && !mode.Ask {
		args = append(args, "-y")
	}
	args = append(args, "--", s.ID)
	return Command{Path: DnfPath, Args: args, Elevate: d.NeedsRoot(), Notes: repoKeyNotes(mode)}, nil
}

// repoKeyNotes: what dnf and pacman do without --accept-repo-keys.
func repoKeyNotes(mode Mode) []string {
	if mode.AcceptRepoKeys && !mode.Ask {
		return nil
	}
	if mode.Unattended {
		return []string{NoteRepoKeysUnattended}
	}
	return []string{NoteRepoKeysAsk}
}

// Notes of dnf and pacman commands.
const (
	NoteRepoKeysAsk        = "the manager asks its own questions (--accept-repo-keys answers them)"
	NoteRepoKeysUnattended = "not run unattended without --accept-repo-keys: the manager would ask its own questions"
)
