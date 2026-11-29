package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// nix: nix --extra-experimental-features "nix-command flakes" profile install
// nixpkgs#<attr>
//
// envmgr writes "nixpkgs#" itself (the id pattern refuses '#', ':' and '/').
// Unfree packages fail; envmgr sets no override. No Mode adds a flag.
type nix struct{}

func (nix) Name() pkgid.Manager { return pkgid.Nix }
func (nix) NeedsRoot() bool     { return false }

func (d nix) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkUnixPath(pkgid.Nix, info.Path, "nix"); err != nil {
		return Command{}, err
	}
	return Command{
		Path:    info.Path,
		Args:    []string{"--extra-experimental-features", "nix-command flakes", "profile", "install", "nixpkgs#" + s.ID},
		Elevate: d.NeedsRoot(),
	}, nil
}
