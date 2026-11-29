package manager

import (
	"context"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// HintPacmanSync is the hint when pacman does not know a name or a download
// fails: the sync databases may be stale. envmgr never runs -Sy or -Syu
// itself (a partial upgrade, or a whole system upgrade).
const HintPacmanSync = "the package databases may be stale: update the whole system yourself with sudo pacman -Syu, then run again"

func (d pacman) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Pacman, q, false, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Pacman, err)
	}
	if err := checkFixedPath(pkgid.Pacman, info.Path, PacmanPath); err != nil {
		return refusedQuery(pkgid.Pacman, err)
	}
	return nil
}

// Installed: pacman -Qq, the names of every installed package, one per line
// (no target, so no "provides" match and no text to interpret). Exit 0 with
// a listing that holds the id exactly is Installed; exit 0 with a clean
// listing without it and nothing at all on standard error is NotInstalled;
// anything else (any other exit code, an empty listing, a line that is not a
// valid pacman id) is unknown. pacman -Qq reads only the local database and
// prints nothing on standard error when it can read all of it, so any text
// there ("error: could not open file .../desc", a config warning) means the
// listing may lack packages: no notice is accepted.
func (d pacman) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Pacman, PacmanPath, []string{"-Qq"}, RootQueryEnv())
	if e != nil {
		return PresenceUnknown, e
	}
	if res.ExitCode != 0 {
		return PresenceUnknown, unknownf(pkgid.Pacman, "%s", exitName("pacman -Qq", res.ExitCode))
	}
	names, ok := idListing(pkgid.Pacman, res.Stdout, "")
	switch {
	case !ok:
		return PresenceUnknown, unknownf(pkgid.Pacman, "pacman -Qq printed something that is not a list of package names")
	case len(names) == 0:
		// A pacman system always has packages: an empty list is no answer.
		return PresenceUnknown, unknownf(pkgid.Pacman, "pacman -Qq listed no package at all")
	case inList(names, s.ID):
		return Installed, nil
	case !blank(res.Stderr):
		return PresenceUnknown, unknownf(pkgid.Pacman, "pacman -Qq wrote to standard error, so its list may be incomplete")
	}
	return NotInstalled, nil
}

// pacmanNotFound is what pacman prints on standard error, in the C locale,
// for a target no repository has (-Si) [to confirm in the container tests].
func pacmanNotFound(id string) string { return "error: package '" + id + "' was not found" }

func (pacman) PreflightRequired() bool { return true }
func (pacman) PreflightProven() bool   { return pacmanPreflightProven || preflightProbeBuild }

// Available: pacman -Si -- <id> must succeed and every "Name : ..." line must
// be exactly the id. A group name (which --noconfirm would install whole) or
// a name another package only provides must fail this. Exit 1 with nothing
// on standard output and only pacmanNotFound on standard error is ErrNotFound
// (with HintPacmanSync); anything else is unknown.
func (d pacman) Available(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (bool, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return false, e
	}
	res, e := q.run(ctx, pkgid.Pacman, PacmanPath, []string{"-Si", "--", s.ID}, RootQueryEnv())
	if e != nil {
		return false, e
	}
	switch res.ExitCode {
	case 0:
	case 1:
		if blank(res.Stdout) && onlyLines(res.Stderr, pacmanNotFound(s.ID)) {
			return false, notFound(pkgid.Pacman, s.ID, HintPacmanSync)
		}
		return false, unknownf(pkgid.Pacman, "pacman -Si exited 1 without saying only that the package was not found")
	default:
		return false, unknownf(pkgid.Pacman, "%s", exitName("pacman -Si", res.ExitCode))
	}
	var names []string
	for _, l := range outputLines(res.Stdout, false) {
		key, value, ok := strings.Cut(l, ":")
		if ok && strings.TrimSpace(key) == "Name" {
			names = append(names, strings.TrimSpace(value))
		}
	}
	if len(names) == 0 {
		return false, unknownf(pkgid.Pacman, "pacman -Si printed no package name")
	}
	if other := otherThan(names, s.ID, false); len(other) > 0 {
		return false, &QueryError{Manager: pkgid.Pacman,
			Reason: "pacman -Si answered for " + shownList(other) + ", not only for a package named exactly " + quote(s.ID),
			Hint:   "envmgr installs exact package names only"}
	}
	return true, nil
}

// Classify: pacman exits 0 on success and non-zero on any error [verify which
// codes]. A failed download (404) means stale databases: the hint says to
// upgrade the system, which envmgr never does.
func (pacman) Classify(exit int, unattended bool) Verdict {
	if exit == 0 {
		return successVerdict("pacman")
	}
	return failedVerdict("pacman", exit, "if a download failed (404), "+HintPacmanSync)
}
