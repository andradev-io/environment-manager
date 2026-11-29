package manager

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// chocoLib is where choco keeps one folder per installed package (under its
// fixed install folder).
const chocoLib = `C:\ProgramData\chocolatey\lib\`

func (d choco) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Choco, q, true, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Choco, err)
	}
	if err := checkFixedPath(pkgid.Choco, info.Path, chocoPath); err != nil {
		return refusedQuery(pkgid.Choco, err)
	}
	return nil
}

// Installed: choco list <id> --exact --limit-output, which lists local
// packages from choco 2.0 on (choco 1.x lists a remote source there).
//
//   - exit 0 with one line "<id>|<version>" (id ignoring case): Installed
//     only if choco's package folder lib\<id> also exists (read through
//     Query.Files), which tells a local install from a remote listing of an
//     old choco; without it, unknown;
//   - exit 0 (or 2, choco's "nothing found" with enhanced exit codes) with no
//     output: NotInstalled;
//   - any other line (a warning, another package) or code is unknown.
func (d choco) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Choco, chocoPath, []string{"list", s.ID, "--exact", "--limit-output"}, windowsEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	lines := outputLines(res.Stdout, false)
	switch {
	case (res.ExitCode == 0 || res.ExitCode == 2) && len(lines) == 0:
		return NotInstalled, nil
	case res.ExitCode != 0:
		return PresenceUnknown, unknownf(pkgid.Choco, "%s", exitName("choco list", res.ExitCode))
	case len(lines) != 1:
		return PresenceUnknown, unknownf(pkgid.Choco, "choco list printed %d lines, not one", len(lines))
	}
	name, version, ok := strings.Cut(lines[0], "|")
	if !ok || !strings.EqualFold(name, s.ID) || version == "" || strings.Contains(version, "|") {
		return PresenceUnknown, unknownf(pkgid.Choco, "choco list printed a line that is not %s|<version>", quote(s.ID))
	}
	if q.Files == nil {
		return PresenceUnknown, unknownf(pkgid.Choco, "no file access was given, so choco's package folder cannot be checked")
	}
	fi, err := q.Files.Stat(chocoLib + s.ID)
	switch {
	case err == nil && fi.IsDir():
		return Installed, nil
	case errors.Is(err, fs.ErrNotExist):
		return PresenceUnknown, &QueryError{Manager: pkgid.Choco,
			Reason: "choco lists the package, but it has no package folder (choco older than 2.0 lists a remote source)",
			Hint:   "envmgr needs choco 2.0 or newer"}
	}
	return PresenceUnknown, unknownf(pkgid.Choco, "choco's package folder for %s cannot be read", quote(s.ID))
}

func (choco) PreflightRequired() bool { return false }
func (choco) PreflightProven() bool   { return true }

func (choco) Available(context.Context, Query, platform.ManagerInfo, catalog.Source) (bool, error) {
	return false, noPreflight(pkgid.Choco)
}

// Classify (choco's documented codes): 0 success; 1641 and 3010 success with
// a restart; 350 (a restart is pending) and 1604 (install suspended) need a
// person; 1, -1 and every other code failed. -1 arrives as 0xFFFFFFFF on
// Windows, so codes are compared as signed 32-bit values.
func (choco) Classify(exit int, unattended bool) Verdict {
	code := int32(HRESULT(exit))
	reason := fmt.Sprintf("choco exited %d", code)
	switch code {
	case 0:
		return successVerdict("choco")
	case 1641, 3010:
		return Verdict{Class: RebootNeeded, Reason: reason + " (a restart finishes the install)", Hint: "restart Windows"}
	case 350:
		return Verdict{Class: NeedsPerson, Reason: reason + " (a restart is pending)", Hint: "restart Windows, then run again"}
	case 1604:
		return Verdict{Class: NeedsPerson, Reason: reason + " (the install was suspended)", Hint: "run it again from an elevated terminal and follow choco's output"}
	}
	return Verdict{Class: Failed, Reason: reason}
}
