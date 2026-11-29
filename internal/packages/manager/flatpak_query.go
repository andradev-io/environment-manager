package manager

import (
	"context"
	"strings"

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

// Installed: flatpak info -- <id>, in every installation (no --user or
// --system), C locale.
//
//   - exit 0: Installed only when a line reads exactly "ID: <id>"; else
//     unknown;
//   - exit 1 with no output: NotInstalled (flatpak prints its error on
//     stderr);
//   - anything else is unknown.
func (d flatpak) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Flatpak, info.Path, []string{"info", "--", s.ID}, unixUserEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	switch res.ExitCode {
	case 0:
		for _, l := range outputLines(res.Stdout, false) {
			if key, value, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(key) == "ID" && strings.TrimSpace(value) == s.ID {
				return Installed, nil
			}
		}
		return PresenceUnknown, unknownf(pkgid.Flatpak, "flatpak info exited 0 without the line ID: %s", s.ID)
	case 1:
		if blank(res.Stdout) {
			return NotInstalled, nil
		}
		return PresenceUnknown, unknownf(pkgid.Flatpak, "flatpak info exited 1 with output")
	}
	return PresenceUnknown, unknownf(pkgid.Flatpak, "%s", exitName("flatpak info", res.ExitCode))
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
