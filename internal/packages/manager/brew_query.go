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
//   - exit 0, a clean listing without it (possibly empty: nothing
//     installed) and a standard error that is empty or only brew's
//     warnings: NotInstalled;
//   - any other exit code, a line that is not a valid brew id ("Warning:",
//     "==>"), or any other standard error: unknown.
//
// brew writes "Warning: ..." notices to standard error in ordinary use
// (deprecations, an unsupported macOS), so refusing every standard error
// would make brew unknown, and installs impossible, on many machines. A
// standard error is accepted only when it starts with "Warning:" and no line
// holds an error marker (stderrErrorMarkers: "Error:", "Permission denied",
// "No such file" and the like); anything else, a Ruby error included, is
// unknown.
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
	names, ok := idListing(b.Name(), res.Stdout, "")
	switch {
	case !ok:
		return PresenceUnknown, unknownf(b.Name(), "brew list printed something that is not a list of names")
	case inList(names, s.ID):
		return Installed, nil
	case !stderrOnlyNotes(res.Stderr, "Warning:"):
		return PresenceUnknown, unknownf(b.Name(), "brew list reported a problem on standard error, so its list may be incomplete")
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
