package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// brew and brew-cask: brew install --formula|--cask <id>, with
// HOMEBREW_NO_INSTALL_UPGRADE=1 (without it, install upgrades an outdated
// formula), HOMEBREW_NO_INSTALL_CLEANUP=1 and, unless Mode.Ask,
// HOMEBREW_NO_ASK=1. Auto-update is left to the user. The id patterns
// refuse '/', so no tap is ever reached.
type brew struct{ cask bool }

func (b brew) Name() pkgid.Manager {
	if b.cask {
		return pkgid.BrewCask
	}
	return pkgid.Brew
}

func (brew) NeedsRoot() bool { return false }

// NoteCaskPassword is shown with cask installs.
const NoteCaskPassword = "a cask may ask for your password itself"

func (b brew) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(b, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkUnixPath(b.Name(), info.Path, "brew"); err != nil {
		return Command{}, err
	}
	kind := "--formula"
	var notes []string
	if b.cask {
		kind = "--cask"
		notes = []string{NoteCaskPassword}
	}
	env := []string{"HOMEBREW_NO_INSTALL_UPGRADE=1", "HOMEBREW_NO_INSTALL_CLEANUP=1"}
	if !mode.Ask {
		env = append(env, "HOMEBREW_NO_ASK=1")
	}
	return Command{
		Path:    info.Path,
		Args:    []string{"install", kind, s.ID},
		Env:     env,
		Elevate: b.NeedsRoot(),
		Notes:   notes,
	}, nil
}
