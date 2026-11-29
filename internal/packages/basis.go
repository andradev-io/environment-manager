package packages

import (
	"context"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// The accessors in this file exist for the install engine
// (internal/packages/install, phase 5 plan section 3.1). They read; nothing
// here writes or starts a process.

// Basis is what a plan was built from, besides the plan: the install engine
// asks other managers about the same catalog entries (section 3.2, step 2),
// looks binaries up again after the run, and runs its queries in the same
// cleaned environment.
type Basis struct {
	// Input is exactly what plan.Build was given: the catalog, the items in
	// entry order, the managers, the binary presence and the driver
	// configuration. Its slices and maps are shared with the plan: read only.
	Input plan.Input
	// Env is the cleaned environment (shell.CleanEnviron of
	// Service.Environ) that planning used.
	Env []string
}

// PlanBasis is PlanDetailed that also returns what plan.Build was given. The
// same errors; it writes nothing and starts no process.
func (s *Service) PlanBasis(ctx context.Context, r Request, m manager.Mode) (Result, Basis, error) {
	return s.planWithBasis(ctx, r, m)
}

// Home returns the envmgr home planning uses: HomeDir, else EnvmgrHome of the
// cleaned environment.
func (s *Service) Home() (string, error) {
	return s.home(shell.CleanEnviron(s.Environ))
}

// FileProbe returns the file access of manager detection: Probe, else
// platform.OSProbe().
func (s *Service) FileProbe() platform.Probe { return s.probe() }

// InsideDotfiles reports whether path is, or lies inside, the registered
// dotfiles repository or a destination of the dotfiles applied record (links
// followed, as for Plan.RepoFile). When anything cannot be read or resolved
// the answer is true, with the reason: the install engine then trusts no
// approval kept at that path (phase 5 plan, section 2). The reason is safe
// for a terminal.
func (s *Service) InsideDotfiles(path string) (bool, string) {
	env := shell.CleanEnviron(s.Environ)
	home, err := s.home(env)
	if err != nil {
		return true, "the envmgr home is not known (" + Safe(err.Error()) + ")"
	}
	inside, note := repoFile(path, false, s.state(runtime.GOOS, home))
	if inside && note == "" {
		note = Safe(path) + " is inside the dotfiles repository or one of its destinations"
	}
	return inside, note
}
