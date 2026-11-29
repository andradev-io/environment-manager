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

// Installed: pacman -Q -- <id>.
//
//   - exit 0: exactly one line "<id> <version>"; another name means pacman
//     matched something that only provides the id: unknown;
//   - exit 1 with no output: NotInstalled (pacman prints its error on
//     stderr);
//   - anything else is unknown.
func (d pacman) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Pacman, PacmanPath, []string{"-Q", "--", s.ID}, RootQueryEnv())
	if e != nil {
		return PresenceUnknown, e
	}
	switch res.ExitCode {
	case 0:
		lines := outputLines(res.Stdout, false)
		if len(lines) != 1 {
			return PresenceUnknown, unknownf(pkgid.Pacman, "pacman -Q printed %d lines, not one", len(lines))
		}
		fields := strings.Fields(lines[0])
		if len(fields) != 2 || fields[0] != s.ID {
			return PresenceUnknown, unknownf(pkgid.Pacman, "pacman -Q answered for another package than %s (one that provides it?)", quote(s.ID))
		}
		return Installed, nil
	case 1:
		if blank(res.Stdout) {
			return NotInstalled, nil
		}
		return PresenceUnknown, unknownf(pkgid.Pacman, "pacman -Q exited 1 with output it does not print for a missing package")
	}
	return PresenceUnknown, unknownf(pkgid.Pacman, "%s", exitName("pacman -Q", res.ExitCode))
}

func (pacman) PreflightRequired() bool { return true }
func (pacman) PreflightProven() bool   { return pacmanPreflightProven || preflightProbeBuild }

// Available: pacman -Si -- <id> must succeed and every "Name : ..." line must
// be exactly the id. A group name (which --noconfirm would install whole) or
// a name another package only provides must fail this. Exit 1 with no output
// is ErrNotFound (with HintPacmanSync); anything else is unknown.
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
		if blank(res.Stdout) {
			return false, notFound(pkgid.Pacman, s.ID, HintPacmanSync)
		}
		return false, unknownf(pkgid.Pacman, "pacman -Si exited 1 with output")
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
