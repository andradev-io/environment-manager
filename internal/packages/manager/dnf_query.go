package manager

import (
	"context"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// RpmPath is the rpm dnf's presence query runs (fixed path only).
const RpmPath = "/usr/bin/rpm"

// HintDnfCache is the hint when dnf does not know a name: the preflight reads
// dnf's cache only and never refreshes it.
const HintDnfCache = "dnf's metadata cache may be missing or stale: run sudo dnf makecache yourself, then run again"

func (d dnf) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Dnf, q, false, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Dnf, err)
	}
	if err := checkFixedPath(pkgid.Dnf, info.Path, DnfPath); err != nil {
		return refusedQuery(pkgid.Dnf, err)
	}
	return nil
}

// Installed: rpm -q --queryformat %{NAME}\n -- <id>.
//
//   - exit 0: every line must be exactly the id (rpm also matches
//     name-version forms; another name is unknown);
//   - exit 1: NotInstalled only when every line of standard output is rpm's
//     "package <id> is not installed" (C locale) and standard error is empty
//     (a damaged database also says "not installed", with an error there);
//   - anything else is unknown.
func (d dnf) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Dnf, RpmPath, []string{"-q", "--queryformat", `%{NAME}\n`, "--", s.ID}, RootQueryEnv())
	if e != nil {
		return PresenceUnknown, e
	}
	lines := outputLines(res.Stdout, true)
	switch res.ExitCode {
	case 0:
		if len(lines) == 0 {
			return PresenceUnknown, unknownf(pkgid.Dnf, "rpm exited 0 without naming the package")
		}
		if other := otherThan(lines, s.ID, false); len(other) > 0 {
			return PresenceUnknown, unknownf(pkgid.Dnf, "rpm answered for %s, not exactly %s", shownList(other), quote(s.ID))
		}
		return Installed, nil
	case 1:
		want := "package " + s.ID + " is not installed"
		if !blank(res.Stderr) {
			return PresenceUnknown, unknownf(pkgid.Dnf, "rpm exited 1 with an error on standard error")
		}
		if len(lines) == 0 {
			return PresenceUnknown, unknownf(pkgid.Dnf, "rpm exited 1 without saying the package is not installed")
		}
		for _, l := range lines {
			if l != want {
				return PresenceUnknown, unknownf(pkgid.Dnf, "rpm exited 1 with output it does not print for a missing package")
			}
		}
		return NotInstalled, nil
	}
	return PresenceUnknown, unknownf(pkgid.Dnf, "%s", exitName("rpm", res.ExitCode))
}

func (dnf) PreflightRequired() bool { return true }
func (dnf) PreflightProven() bool   { return dnfPreflightProven || preflightProbeBuild }

// Available: dnf repoquery --quiet --cacheonly --queryformat %{name}\n -- <id>.
// dnf also resolves "provides" and name-version specs, so every name printed
// must be exactly the id: another name (a package that only provides it, a
// version spec) is refused as unknown. No output is ErrNotFound. The cache is
// read only (no download). Any non-zero exit is unknown.
func (d dnf) Available(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (bool, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return false, e
	}
	args := []string{"repoquery", "--quiet", "--cacheonly", "--queryformat", `%{name}\n`, "--", s.ID}
	res, e := q.run(ctx, pkgid.Dnf, DnfPath, args, RootQueryEnv())
	if e != nil {
		return false, e
	}
	if res.ExitCode != 0 {
		return false, unknownf(pkgid.Dnf, "%s", exitName("dnf repoquery", res.ExitCode))
	}
	lines := outputLines(res.Stdout, true)
	if len(lines) == 0 {
		return false, notFound(pkgid.Dnf, s.ID, HintDnfCache)
	}
	if other := otherThan(lines, s.ID, false); len(other) > 0 {
		return false, &QueryError{Manager: pkgid.Dnf,
			Reason: "the name resolves to " + shownList(other) + ", not only to a package named exactly " + quote(s.ID),
			Hint:   "envmgr installs exact package names only"}
	}
	return true, nil
}

// Classify: dnf4 documents 0 success, 1 error, 3 unknown error and 200 a
// lock problem; dnf5 documents 0, 1 and 2 (argument error). 200 stops dnf for
// the run; every other non-zero code is Failed.
func (dnf) Classify(exit int, unattended bool) Verdict {
	switch exit {
	case 0:
		return successVerdict("dnf")
	case 200:
		return Verdict{Class: ManagerBroken, Reason: "dnf exited 200 (it could not take its lock)",
			Hint: "another dnf or PackageKit may be running: wait for it, then run again"}
	}
	return failedVerdict("dnf", exit, "")
}
