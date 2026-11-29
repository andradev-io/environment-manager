package manager

import (
	"context"
	"strings"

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

// Installed: brew list --formula|--cask --versions <id>, with the caller's
// environment (C locale).
//
//   - exit 0: exactly one line whose first word is the id (another name, such
//     as the formula an alias points to, is unknown);
//   - exit 1 with no output: NotInstalled;
//   - anything else is unknown.
func (b brew) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := b.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, b.Name(), info.Path, []string{"list", b.kindFlag(), "--versions", s.ID}, unixUserEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	switch res.ExitCode {
	case 0:
		lines := outputLines(res.Stdout, false)
		if len(lines) != 1 {
			return PresenceUnknown, unknownf(b.Name(), "brew list printed %d lines, not one", len(lines))
		}
		fields := strings.Fields(lines[0])
		if len(fields) < 2 || fields[0] != s.ID {
			return PresenceUnknown, unknownf(b.Name(), "brew list answered for another name than %s", quote(s.ID))
		}
		return Installed, nil
	case 1:
		if blank(res.Stdout) {
			return NotInstalled, nil
		}
		return PresenceUnknown, unknownf(b.Name(), "brew list exited 1 with output")
	}
	return PresenceUnknown, unknownf(b.Name(), "%s", exitName("brew list", res.ExitCode))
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
