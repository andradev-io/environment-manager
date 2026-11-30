package manager

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

type classRow struct {
	exit  int
	class Class
	hint  string // a substring the hint must hold ("" = not checked)
}

// TestClassifyTable: every exit code of the section 3.3 table.
func TestClassifyTable(t *testing.T) {
	w := func(u uint32) []int { p, n := hr(u); return []int{p, n} }
	allOnes, _ := hr(0xFFFFFFFF)
	rows := map[pkgid.Manager][]classRow{
		pkgid.Apt:      {{0, Success, ""}, {100, Failed, "--refresh"}, {1, Failed, ""}, {-1, Failed, ""}},
		pkgid.Dnf:      {{0, Success, ""}, {1, Failed, ""}, {2, Failed, ""}, {3, Failed, ""}, {200, ManagerBroken, "PackageKit"}, {100, Failed, ""}},
		pkgid.Pacman:   {{0, Success, ""}, {1, Failed, "pacman -Syu"}, {2, Failed, ""}},
		pkgid.Brew:     {{0, Success, ""}, {1, Failed, ""}},
		pkgid.BrewCask: {{0, Success, ""}, {1, Failed, ""}},
		pkgid.Nix:      {{0, Success, ""}, {1, Failed, ""}, {101, Failed, ""}},
		pkgid.Flatpak:  {{0, Success, ""}, {1, Failed, ""}},
		pkgid.Scoop:    {{0, Success, ""}, {1, Failed, ""}},
		pkgid.Choco: {{0, Success, ""}, {1, Failed, ""}, {-1, Failed, ""}, {allOnes, Failed, ""},
			{1641, RebootNeeded, "restart"}, {3010, RebootNeeded, "restart"}, {350, NeedsPerson, "restart"}, {1604, NeedsPerson, ""}, {2, Failed, ""}},
	}
	winget := []struct {
		code  uint32
		class Class
	}{
		{0x8A150061, Already}, {0x8A15002B, Already}, {0x8A15010D, Already},
		{0x8A150109, RebootNeeded}, {0x8A15010B, RebootNeeded},
		{0x8A15010A, NeedsPerson}, {0x8A15010C, NeedsPerson}, {0x8A150041, NeedsPerson}, {0x8A150046, NeedsPerson},
		{0x8A150019, NeedsPerson}, {0x8A150056, NeedsPerson}, {0x8A15007D, NeedsPerson},
		{0x8A15010F, NeedsPerson}, {0x8A15003A, NeedsPerson},
		{0x8A150014, Failed}, {0x8A150016, Failed}, {0x8A150010, Failed}, {0x8A150008, Failed}, {0x8A150011, Failed},
		{0x8A150001, Failed}, {1, Failed},
	}
	rows[pkgid.Winget] = []classRow{{0, Success, ""}}
	for _, c := range winget {
		for _, e := range w(c.code) {
			rows[pkgid.Winget] = append(rows[pkgid.Winget], classRow{e, c.class, ""})
		}
	}
	for _, m := range pkgid.All() {
		if len(rows[m]) == 0 {
			t.Fatalf("%s has no classify rows", m)
		}
		for _, r := range rows[m] {
			for _, unattended := range []bool{false, true} {
				v := driver(t, m).Classify(r.exit, unattended)
				if v.Class != r.class {
					t.Errorf("%s exit %d (0x%08X): %s, want %s (%q)", m, r.exit, uint32(r.exit), v.Class, r.class, v.Reason)
				}
				if v.Reason == "" {
					t.Errorf("%s exit %d: no reason", m, r.exit)
				}
				if r.hint != "" && !strings.Contains(v.Hint, r.hint) {
					t.Errorf("%s exit %d: hint %q lacks %q", m, r.exit, v.Hint, r.hint)
				}
			}
		}
	}
}

// TestWingetReasonInHex: winget failures name the code in hex, the same for
// both ways Go can report it.
func TestWingetReasonInHex(t *testing.T) {
	p, n := hr(0x8A150016)
	agreeCode, _ := hr(0x8A150041)
	for _, e := range []int{p, n} {
		v := driver(t, pkgid.Winget).Classify(e, true)
		if !strings.Contains(v.Reason, "0x8A150016") {
			t.Errorf("exit %d: reason %q", e, v.Reason)
		}
	}
	if HRESULT(p) != HRESULT(n) || HRESULT(p) != 0x8A150016 {
		t.Errorf("HRESULT %08X %08X", HRESULT(p), HRESULT(n))
	}
	if v := driver(t, pkgid.Winget).Classify(agreeCode, true); !strings.Contains(v.Hint, "--accept-agreements") {
		t.Errorf("agreements hint %q", v.Hint)
	}
}

// TestZeroVerdictIsFailed: a Verdict nobody filled in never reads as success.
func TestZeroVerdictIsFailed(t *testing.T) {
	var v Verdict
	if v.Class != Failed || Failed.String() != "failed" {
		t.Fatalf("zero class %s", v.Class)
	}
	var p Presence
	if p != PresenceUnknown || p.String() != "unknown" {
		t.Fatalf("zero presence %s", p)
	}
	for c, s := range map[Class]string{Success: "success", Already: "already installed", RebootNeeded: "reboot needed", NeedsPerson: "needs a person", ManagerBroken: "manager broken"} {
		if c.String() != s {
			t.Errorf("%d: %q", c, c.String())
		}
	}
}
