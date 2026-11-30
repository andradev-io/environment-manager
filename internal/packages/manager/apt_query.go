package manager

import (
	"context"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// The apt query tools, at their fixed paths only (their answers decide what
// runs as root).
const (
	DpkgQueryPath = "/usr/bin/dpkg-query"
	AptCachePath  = "/usr/bin/apt-cache"
)

// HintAptRefresh is the hint when apt does not know a name or an install
// fails: the package lists may be missing (a fresh container) or stale.
const HintAptRefresh = "the package lists may be missing or stale: run sudo apt-get update yourself, then run again (envmgr packages install can do it with --refresh)"

// aptQueryCheck is what every apt query checks first.
func (d apt) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Apt, q, false, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Apt, err)
	}
	if err := checkFixedPath(pkgid.Apt, info.Path, AptPath); err != nil {
		return refusedQuery(pkgid.Apt, err)
	}
	if err := checkAptSuffix(s.ID); err != nil {
		return refusedQuery(pkgid.Apt, err)
	}
	return nil
}

// aptQueryFormat prints one "name status" line per matching package; the
// "\n" is dpkg-query's own escape (documented), not a newline in the argv.
const aptQueryFormat = `--showformat=${Package} ${db:Status-Status}\n`

// dpkgNotFound is what dpkg-query prints on standard error, in the C locale,
// when no package matches [to confirm in the container tests].
func dpkgNotFound(id string) string { return "dpkg-query: no packages found matching " + id }

// Installed: dpkg-query -W --showformat=... -- <id>.
//
//   - exit 0: every line must name exactly the id (one per architecture);
//     all "installed" is Installed, all "not-installed" or "config-files" is
//     NotInstalled, anything else (half-installed, unpacked, triggers, a mix)
//     is unknown: a person should look at a package dpkg left half done;
//   - exit 1 (documented: no package found) with nothing on standard output
//     and only dpkgNotFound on standard error: NotInstalled;
//   - anything else (exit 2 is a dpkg-query error) is unknown.
func (d apt) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Apt, DpkgQueryPath, []string{"-W", aptQueryFormat, "--", s.ID}, RootQueryEnv())
	if e != nil {
		return PresenceUnknown, e
	}
	switch res.ExitCode {
	case 0:
	case 1:
		if blank(res.Stdout) && onlyLines(res.Stderr, dpkgNotFound(s.ID)) {
			return NotInstalled, nil
		}
		return PresenceUnknown, unknownf(pkgid.Apt, "dpkg-query exited 1 without saying only that no package matches")
	default:
		return PresenceUnknown, unknownf(pkgid.Apt, "%s", exitName("dpkg-query", res.ExitCode))
	}
	lines := outputLines(res.Stdout, false)
	if len(lines) == 0 {
		return PresenceUnknown, unknownf(pkgid.Apt, "dpkg-query exited 0 without naming the package")
	}
	installed, absent := 0, 0
	var odd []string
	for _, l := range lines {
		name, status, ok := strings.Cut(l, " ")
		if !ok || name != s.ID {
			return PresenceUnknown, unknownf(pkgid.Apt, "dpkg-query answered for another name than %s", quote(s.ID))
		}
		switch status {
		case "installed":
			installed++
		case "not-installed", "config-files":
			absent++
		default:
			odd = append(odd, status)
		}
	}
	switch {
	case len(odd) > 0:
		return PresenceUnknown, &QueryError{Manager: pkgid.Apt,
			Reason: "dpkg reports the package as " + shownList(odd),
			Hint:   "finish or repair it yourself (sudo dpkg --configure -a), then run again"}
	case installed > 0 && absent == 0:
		return Installed, nil
	case installed == 0:
		return NotInstalled, nil
	}
	return PresenceUnknown, unknownf(pkgid.Apt, "dpkg reports the package installed for some architectures only")
}

func (apt) PreflightRequired() bool { return true }
func (apt) PreflightProven() bool   { return aptPreflightProven || preflightProbeBuild }

// Available: apt-cache pkgnames -- <id> lists every package name that starts
// with the id; the id must be one of its lines exactly. apt-get reads an
// unknown name holding '.', '?' or '*' as a regular expression and may install
// many packages, so nothing short of an exact line passes. Exit 0 without the
// line is ErrNotFound (with HintAptRefresh); any other exit is unknown.
func (d apt) Available(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (bool, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return false, e
	}
	res, e := q.run(ctx, pkgid.Apt, AptCachePath, []string{"pkgnames", "--", s.ID}, RootQueryEnv())
	if e != nil {
		return false, e
	}
	if res.ExitCode != 0 {
		return false, unknownf(pkgid.Apt, "%s", exitName("apt-cache", res.ExitCode))
	}
	for _, l := range outputLines(res.Stdout, false) {
		if l == s.ID {
			return true, nil
		}
	}
	return false, notFound(pkgid.Apt, s.ID, HintAptRefresh)
}

// Classify: apt-get exits 0 on success and 100 on any error (documented).
func (apt) Classify(exit int, unattended bool) Verdict {
	if exit == 0 {
		return successVerdict("apt-get")
	}
	return failedVerdict("apt-get", exit, HintAptRefresh)
}
