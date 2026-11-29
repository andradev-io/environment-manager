package manager

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// choco: choco install <id> --no-progress [-y]
//
// choco's -y also accepts licences, so it is added only with
// Mode.AcceptAgreements, and never with Mode.Ask (it is a yes flag). choco
// needs an elevated terminal (NeedsRoot); envmgr never elevates it itself.
type choco struct{}

// chocoPath is the one program a choco command may start (the same path
// manager detection accepts).
const chocoPath = `C:\ProgramData\chocolatey\bin\choco.exe`

func (choco) Name() pkgid.Manager { return pkgid.Choco }
func (choco) NeedsRoot() bool     { return true }

// Notes of choco commands.
const (
	NoteChocoElevated   = "needs an elevated (administrator) terminal"
	NoteChocoAgreements = "not run unattended without --accept-agreements: choco would ask to accept the licence"
)

func (d choco) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	// choco runs elevated, so like the Unix root managers it runs from its
	// fixed path only, whatever detection (or a caller's input) reported.
	if err := checkFixedPath(pkgid.Choco, info.Path, chocoPath); err != nil {
		return Command{}, err
	}
	args := []string{"install", s.ID, "--no-progress"}
	notes := []string{NoteChocoElevated}
	if mode.AcceptAgreements && !mode.Ask {
		args = append(args, "-y")
	} else if mode.Unattended {
		notes = append(notes, NoteChocoAgreements)
	}
	return Command{Path: info.Path, Args: args, Elevate: d.NeedsRoot(), Notes: notes}, nil
}
