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

// chocoMajor reads the output of "choco --version" (one line, such as
// "2.2.2" or "2.0.0-beta") and returns its major version.
func chocoMajor(out []byte) (int, bool) {
	lines := outputLines(out, false)
	if len(lines) != 1 {
		return 0, false
	}
	major, rest, ok := strings.Cut(lines[0], ".")
	if !ok || major == "" || len(major) > 4 || rest == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(major); i++ {
		if major[i] < '0' || major[i] > '9' {
			return 0, false
		}
		n = n*10 + int(major[i]-'0')
	}
	return n, true
}

// chocoVersionOK runs choco --version first: before 2.0, "choco list" lists
// a remote source (network, and an answer about the source, not this
// machine), so such a choco is not used at all (ErrManagerUnusable).
func chocoVersionOK(ctx context.Context, q Query) *QueryError {
	res, e := q.run(ctx, pkgid.Choco, chocoPath, []string{"--version"}, windowsEnv(q.Env))
	if e != nil {
		return e
	}
	if res.ExitCode != 0 {
		return unknownf(pkgid.Choco, "%s", exitName("choco --version", res.ExitCode))
	}
	major, ok := chocoMajor(res.Stdout)
	if !ok {
		return unknownf(pkgid.Choco, "choco --version printed no version envmgr can read")
	}
	if major < 2 {
		return &QueryError{Manager: pkgid.Choco, Unusable: true,
			Reason: fmt.Sprintf("choco %d.x is older than 2.0, whose list command reads a remote source", major),
			Hint:   "upgrade Chocolatey to 2.0 or newer yourself"}
	}
	return nil
}

// Installed needs Query.Files and three answers, all positive:
//
//  1. choco --version is 2.0 or newer (chocoVersionOK; older: unusable, and
//     nothing else runs);
//  2. choco list <id> --exact --limit-output (local packages from 2.0 on);
//  3. choco's package folder C:\ProgramData\chocolatey\lib\<id>.
//
// One line "<id>|<version>" (id ignoring case) and the folder: Installed.
// No line (exit 0, or 2, choco's "nothing found" with enhanced exit codes)
// and the folder does not exist: NotInstalled. Anything else (the two
// disagree, a warning or other line, another exit code, an unreadable
// folder) is unknown.
func (d choco) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	if q.Files == nil {
		return PresenceUnknown, unknownf(pkgid.Choco, "no file access was given, so choco's package folder cannot be checked")
	}
	if e := chocoVersionOK(ctx, q); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Choco, chocoPath, []string{"list", s.ID, "--exact", "--limit-output"}, windowsEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	lines := outputLines(res.Stdout, false)
	listed := false
	switch {
	case (res.ExitCode == 0 || res.ExitCode == 2) && len(lines) == 0:
	case res.ExitCode != 0:
		return PresenceUnknown, unknownf(pkgid.Choco, "%s", exitName("choco list", res.ExitCode))
	case len(lines) != 1:
		return PresenceUnknown, unknownf(pkgid.Choco, "choco list printed %d lines, not one", len(lines))
	default:
		name, version, ok := strings.Cut(lines[0], "|")
		if !ok || !strings.EqualFold(name, s.ID) || version == "" || strings.Contains(version, "|") {
			return PresenceUnknown, unknownf(pkgid.Choco, "choco list printed a line that is not %s|<version>", quote(s.ID))
		}
		listed = true
	}
	fi, err := q.Files.Stat(chocoLib + s.ID)
	folder := err == nil && fi.IsDir()
	absent := errors.Is(err, fs.ErrNotExist)
	switch {
	case listed && folder:
		return Installed, nil
	case !listed && absent:
		return NotInstalled, nil
	case listed && absent:
		return PresenceUnknown, &QueryError{Manager: pkgid.Choco,
			Reason: "choco lists the package, but it has no package folder"}
	case !listed && folder:
		return PresenceUnknown, &QueryError{Manager: pkgid.Choco,
			Reason: "choco has a package folder for " + quote(s.ID) + " but does not list it",
			Hint:   "a failed or partial install? check it with choco list yourself"}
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
