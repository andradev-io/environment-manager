package secretcheck

import (
	"context"
	"os/exec"
)

// InstallPlan is what installing gopass would do on this machine, shown to
// the user before anything runs.
type InstallPlan struct {
	// Manual: only instructions; nothing can be run.
	Manual bool
	// Lines are what will run, or the instructions, shown in full before
	// confirming. They may come from package managers: escape them.
	Lines []string
	// Elevated: the run needs administrator rights.
	Elevated bool
}

// Installer installs gopass. Phase 2 declares it only; nothing implements it
// yet and callers leave it nil (phase 5 provides it through the packages
// feature).
//
// It is stateful: Command runs what the last Plan showed. Plan may be slow
// (it queries package managers) and changes nothing. Command must be quick
// and run no query; it leaves Stdin and Stdout unset (the caller attaches the
// terminal, never envmgr's stdout) and is not used when the plan is Manual.
type Installer interface {
	Plan(ctx context.Context) (InstallPlan, error)
	Command(ctx context.Context) (*exec.Cmd, error)
}
