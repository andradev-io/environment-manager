package manager

import (
	"context"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/platform"
)

func (b brew) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(b.Name(), q, false, true); e != nil {
		return e
	}
	if err := checkSource(b, info, s, false); err != nil {
		return refusedQuery(b.Name(), err)
	}
	if err := checkUnixPath(b.Name(), info.Path, "brew"); err != nil {
		return refusedQuery(b.Name(), err)
	}
	return nil
}

func (b brew) kindFlag() string {
	if b.cask {
		return "--cask"
	}
	return "--formula"
}

// Installed: brew list --formula|--cask -1, the names of every installed
// formula (or cask), one per line, with the caller's environment (C locale).
// brew exits 1 for any error as for a missing name, so no target is passed
// and nothing is read from an exit code alone:
//
//   - exit 0 and a clean listing holding the id exactly: Installed;
//   - exit 0 and a clean listing without it (possibly empty: nothing
//     installed): NotInstalled;
//   - any other exit code, or a line that cannot be a name: unknown.
func (b brew) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := b.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, b.Name(), info.Path, []string{"list", b.kindFlag(), "-1"}, unixUserEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	if res.ExitCode != 0 {
		return PresenceUnknown, unknownf(b.Name(), "%s", exitName("brew list", res.ExitCode))
	}
	names, ok := nameListing(res.Stdout)
	if !ok {
		return PresenceUnknown, unknownf(b.Name(), "brew list printed something that is not a list of names")
	}
	if inList(names, s.ID) {
		return Installed, nil
	}
	return NotInstalled, nil
}

func (brew) PreflightRequired() bool { return false }
func (brew) PreflightProven() bool   { return true }

func (b brew) Available(context.Context, Query, platform.ManagerInfo, catalog.Source) (bool, error) {
	return false, noPreflight(b.Name())
}

// Classify: brew exits 0 on success, non-zero on failure [verify codes].
func (b brew) Classify(exit int, unattended bool) Verdict {
	if exit == 0 {
		return successVerdict("brew")
	}
	hint := ""
	if b.cask && unattended {
		hint = "a cask may need your password: run it in a terminal without --yes"
	}
	return failedVerdict("brew", exit, hint)
}
