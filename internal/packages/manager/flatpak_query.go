package manager

import (
	"context"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

func (d flatpak) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Flatpak, q, false, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Flatpak, err)
	}
	if err := checkUnixPath(pkgid.Flatpak, info.Path, "flatpak"); err != nil {
		return refusedQuery(pkgid.Flatpak, err)
	}
	return nil
}

// flatpakListHeader is the column title flatpak may print above the list
// (C locale) [to confirm in the container tests; flatpak prints titles only
// on a terminal, as far as known].
const flatpakListHeader = "Application ID"

// Installed: flatpak list --columns=application, the ids of everything
// installed (apps and runtimes, every installation), one per line, C locale.
// flatpak exits 1 for any error as for a missing ref, so no target is passed:
//
//   - exit 0 and a clean listing holding the id exactly: Installed;
//   - exit 0, a clean listing without it (possibly empty) and a standard
//     error that is empty or only flatpak's notices: NotInstalled;
//   - any other exit code, a line that is not a valid flatpak id, a listing
//     that is only the column title, or any other standard error: unknown.
//
// flatpak writes a notice to standard error on every command when
// XDG_DATA_DIRS lacks its export folders ("Note that the directories ...
// are not in the search path ..."), and warnings as "warning: ...". Such a
// notice is accepted when no line of it holds an error marker
// (stderrErrorMarkers); flatpak's own errors ("error: ...") never are.
func (d flatpak) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Flatpak, info.Path, []string{"list", "--columns=application"}, unixUserEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	if res.ExitCode != 0 {
		return PresenceUnknown, unknownf(pkgid.Flatpak, "%s", exitName("flatpak list", res.ExitCode))
	}
	ids, ok := idListing(pkgid.Flatpak, res.Stdout, flatpakListHeader)
	switch {
	case !ok:
		return PresenceUnknown, unknownf(pkgid.Flatpak, "flatpak list printed something that is not a list of ids")
	case inList(ids, s.ID):
		return Installed, nil
	case !stderrOnlyNotes(res.Stderr, "Note that", "warning:"):
		return PresenceUnknown, unknownf(pkgid.Flatpak, "flatpak list reported a problem on standard error, so its list may be incomplete")
	}
	return NotInstalled, nil
}

func (flatpak) PreflightRequired() bool { return false }
func (flatpak) PreflightProven() bool   { return true }

func (flatpak) Available(context.Context, Query, platform.ManagerInfo, catalog.Source) (bool, error) {
	return false, noPreflight(pkgid.Flatpak)
}

// Classify: flatpak exits 0 on success, non-zero on failure [verify codes].
func (flatpak) Classify(exit int, unattended bool) Verdict {
	if exit == 0 {
		return successVerdict("flatpak")
	}
	hint := ""
	if unattended {
		hint = "a system-wide install may need your password: run it in a terminal without --yes"
	}
	return failedVerdict("flatpak", exit, hint)
}
