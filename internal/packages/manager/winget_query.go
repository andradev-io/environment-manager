package manager

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// HRESULT returns an exit code as the 32-bit value Windows reported. Go
// reports winget's HRESULTs as large positive ints on 64-bit systems and as
// negative ints where int is 32 bits; both convert to the same uint32.
func HRESULT(exit int) uint32 { return uint32(exit) }

// winget HRESULTs (returnCodes.md in the winget-cli repository).
const (
	wingetNoApplicationsFound      uint32 = 0x8A150014
	wingetPackageAgreements        uint32 = 0x8A150041
	wingetSourceAgreements         uint32 = 0x8A150046
	wingetAlreadyInstalled         uint32 = 0x8A150061
	wingetUpdateNotApplicable      uint32 = 0x8A15002B
	wingetInstallAlreadyInstalled  uint32 = 0x8A15010D
	wingetRebootToFinish           uint32 = 0x8A150109
	wingetRebootInitiated          uint32 = 0x8A15010B
	wingetRebootRequiredFirst      uint32 = 0x8A15010A
	wingetCancelled                uint32 = 0x8A15010C
	wingetRequiresAdmin            uint32 = 0x8A150019
	wingetElevationMismatch        uint32 = 0x8A150056
	wingetElevationProhibited      uint32 = 0x8A15007D
	wingetBlockedByPolicy          uint32 = 0x8A15010F
	wingetBlockedByPolicyInstaller uint32 = 0x8A15003A
)

// HintAgreements is the hint when winget waits for agreements.
const HintAgreements = "winget asks to accept agreements: run it in a terminal, or add --accept-agreements"

func (d winget) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Winget, q, true, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Winget, err)
	}
	if err := checkWindowsPath(pkgid.Winget, info.Path, "winget.exe"); err != nil {
		return refusedQuery(pkgid.Winget, err)
	}
	return nil
}

// Installed: winget list --id <id> --exact --disable-interactivity, without
// --source so that programs installed outside winget can match.
//
//   - exit 0: Installed only when the output holds the id as a word
//     (ignoring case, as winget does); else unknown (a truncated column, a
//     localized table envmgr cannot read);
//   - 0x8A150014 (no installed package found): NotInstalled;
//   - 0x8A150041, 0x8A150046 (agreements): unknown, needs a person;
//   - anything else is unknown.
func (d winget) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	args := []string{"list", "--id", s.ID, "--exact", "--disable-interactivity"}
	res, e := q.run(ctx, pkgid.Winget, info.Path, args, windowsEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	switch code := HRESULT(res.ExitCode); code {
	case 0:
		if hasWord(res.Stdout, s.ID) {
			return Installed, nil
		}
		return PresenceUnknown, unknownf(pkgid.Winget, "winget list exited 0, but its output does not show %s", quote(s.ID))
	case wingetNoApplicationsFound:
		return NotInstalled, nil
	case wingetPackageAgreements, wingetSourceAgreements:
		return PresenceUnknown, &QueryError{Manager: pkgid.Winget, Reason: fmt.Sprintf("winget list exited 0x%08X (agreements not accepted)", code),
			Hint: HintAgreements, NeedsPerson: true}
	default:
		return PresenceUnknown, unknownf(pkgid.Winget, "winget list exited 0x%08X", code)
	}
}

// hasWord reports whether id appears in out as a whole word: delimited by
// space, control characters or the ends (ignoring case).
func hasWord(out []byte, id string) bool {
	words := strings.FieldsFunc(string(out), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	for _, w := range words {
		if strings.EqualFold(w, id) {
			return true
		}
	}
	return false
}

func (winget) PreflightRequired() bool { return false }
func (winget) PreflightProven() bool   { return true }

func (winget) Available(context.Context, Query, platform.ManagerInfo, catalog.Source) (bool, error) {
	return false, noPreflight(pkgid.Winget)
}

// Classify compares the exit code as a uint32 HRESULT (section 3.3).
func (winget) Classify(exit int, unattended bool) Verdict {
	code := HRESULT(exit)
	reason := fmt.Sprintf("winget exited 0x%08X", code)
	if code == 0 {
		return successVerdict("winget")
	}
	person := func(what, hint string) Verdict {
		return Verdict{Class: NeedsPerson, Reason: reason + " (" + what + ")", Hint: hint}
	}
	switch code {
	case wingetAlreadyInstalled, wingetUpdateNotApplicable, wingetInstallAlreadyInstalled:
		return Verdict{Class: Already, Reason: reason + " (already installed)"}
	case wingetRebootToFinish, wingetRebootInitiated:
		return Verdict{Class: RebootNeeded, Reason: reason + " (a restart finishes the install)", Hint: "restart Windows"}
	case wingetRebootRequiredFirst:
		return person("a restart is needed before this install", "restart Windows, then run again")
	case wingetCancelled:
		return person("the installer was cancelled", "run again and let the installer finish")
	case wingetPackageAgreements, wingetSourceAgreements:
		return person("agreements not accepted", HintAgreements)
	case wingetRequiresAdmin:
		return person("needs administrator rights", "run it from an elevated terminal")
	case wingetElevationMismatch, wingetElevationProhibited:
		return person("the installer needs another elevation", "run it from a normal terminal, or from an elevated one if the installer says so")
	case wingetBlockedByPolicy, wingetBlockedByPolicyInstaller:
		return person("blocked by a policy on this machine", "ask whoever manages this machine")
	}
	return Verdict{Class: Failed, Reason: reason}
}
