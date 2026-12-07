package pkgid

import (
	"errors"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// The fuzz targets check, for any input, that nothing panics, that a refusal
// matches ErrInvalid, and that whatever is accepted satisfies the section 4.2
// invariants, re-checked here independently of the implementation.
// Run each one bounded, for example:
//
//	go test ./internal/packages/pkgid -run '^$' -fuzz '^FuzzCheckID$' -fuzztime 30s

// refusedEverywhere are the characters no accepted id may contain ('@' is
// handled separately: pacman and brew allow it after the first character).
const refusedEverywhere = "/\\:=#%!^&|<>*?[]{}();$'\"`,~ "

func FuzzCheckID(f *testing.F) {
	for i, m := range All() {
		c := idCases[m]
		for _, id := range append(append([]string{}, c.ok...), c.bad...) {
			f.Add(uint8(i), id)
		}
	}
	f.Add(uint8(200), "git")
	f.Fuzz(func(t *testing.T, mi uint8, id string) {
		managers := All()
		var m Manager
		if int(mi) < len(managers) {
			m = managers[mi]
		} else {
			m = Manager([]string{"zypper", "apk", "release", "", "Apt"}[int(mi)%5])
		}
		err := CheckID(m, id)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("CheckID(%q, %q) error %v does not match ErrInvalid", m, id, err)
			}
			if strings.ContainsAny(err.Error(), "\n\r\x1b") {
				t.Fatalf("raw control character in error %q", err.Error())
			}
			return
		}
		if !Known(m) {
			t.Fatalf("CheckID accepted an id for unknown manager %q", m)
		}
		max := MaxIDLen
		if m == Flatpak {
			max = MaxFlatpakIDLen
		}
		if id == "" || len(id) > max {
			t.Fatalf("%s: accepted id of %d bytes", m, len(id))
		}
		for i := 0; i < len(id); i++ {
			if id[i] <= ' ' || id[i] >= 0x7f {
				t.Fatalf("%s: accepted %q with byte %#x", m, id, id[i])
			}
		}
		first := id[0]
		if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9' || first == '_' && m == Nix) {
			t.Fatalf("%s: accepted %q starting with %q", m, id, first)
		}
		if strings.ContainsAny(id, refusedEverywhere) {
			t.Fatalf("%s: accepted %q with a refused character", m, id)
		}
		if at := strings.IndexByte(id, '@'); at >= 0 && m != Pacman && m != Brew && m != BrewCask {
			t.Fatalf("%s: accepted %q with '@'", m, id)
		}
		if strings.Contains(id, "..") || strings.HasSuffix(id, ".") {
			t.Fatalf("%s: accepted %q with '..' or a trailing '.'", m, id)
		}
		lower := strings.ToLower(id)
		switch m {
		case Apt:
			if strings.HasSuffix(id, "-") || strings.HasSuffix(id, "+") || id != lower || len(id) < 2 {
				t.Fatalf("apt: accepted %q", id)
			}
		case Dnf:
			if strings.HasSuffix(lower, ".rpm") {
				t.Fatalf("dnf: accepted %q", id)
			}
		case Pacman:
			if strings.Contains(lower, ".pkg.tar") || id != lower {
				t.Fatalf("pacman: accepted %q", id)
			}
		case Brew, BrewCask:
			if id != lower || strings.HasSuffix(id, ".rb") || strings.HasSuffix(id, ".json") || strings.Contains(id, ".bottle.") {
				t.Fatalf("%s: accepted %q", m, id)
			}
		case Winget:
			if n := strings.Count(id, "."); n < 1 || n > 7 {
				t.Fatalf("winget: accepted %q with %d dots", id, n)
			}
		case Scoop:
			if strings.HasSuffix(lower, ".json") {
				t.Fatalf("scoop: accepted %q", id)
			}
		case Choco:
			if lower == "all" || strings.HasSuffix(lower, ".config") || strings.HasSuffix(lower, ".nupkg") || strings.HasSuffix(lower, ".nuspec") || strings.Contains(id, "+") {
				t.Fatalf("choco: accepted %q", id)
			}
		case Nix:
			if first >= '0' && first <= '9' {
				t.Fatalf("nix: accepted %q", id)
			}
		case Flatpak:
			if strings.Count(id, ".") < 2 || strings.HasSuffix(lower, ".flatpak") || strings.HasSuffix(lower, ".flatpakref") || strings.HasSuffix(lower, ".flatpakrepo") {
				t.Fatalf("flatpak: accepted %q", id)
			}
		}
		// Deterministic.
		if CheckID(m, id) != nil {
			t.Fatalf("%s: %q accepted once, refused the second time", m, id)
		}
	})
}

func FuzzValidName(f *testing.F) {
	for _, s := range []string{"git", "a", "dev-tools", "a..b", "-a", "A", "a.b_c-d", "é", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !ValidName(s) {
			return
		}
		if len(s) < 1 || len(s) > MaxNameLen || strings.Contains(s, "..") {
			t.Fatalf("accepted %q", s)
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
				t.Fatalf("accepted %q with %q", s, c)
			}
		}
		if !isLowerAlnum(s[0]) || !isLowerAlnum(s[len(s)-1]) {
			t.Fatalf("accepted %q", s)
		}
	})
}

func isLowerAlnum(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

func FuzzCheckBucket(f *testing.F) {
	for _, s := range []string{"main", "extras", "con", "a/b", "-x", "nerd-fonts", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		err := CheckBucket(s)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %v does not match ErrInvalid", err)
			}
			return
		}
		if len(s) < 1 || len(s) > MaxBucketLen || s[0] == '-' || isWindowsDeviceName(s) {
			t.Fatalf("accepted %q", s)
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				t.Fatalf("accepted %q with %q", s, c)
			}
		}
	})
}

func FuzzCheckBinary(f *testing.F) {
	for _, s := range []string{"git", "rg.exe", "con", "../x", "python3.12", "a..b", "x."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		err := CheckBinary(s)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %v does not match ErrInvalid", err)
			}
			return
		}
		if len(s) < 1 || len(s) > MaxBinaryLen || strings.ContainsAny(s, "/\\: ") || strings.Contains(s, "..") || strings.HasSuffix(s, ".") {
			t.Fatalf("accepted %q", s)
		}
		if s[0] == '-' || s[0] == '.' || s[0] == '_' || s[0] == '+' {
			t.Fatalf("accepted %q", s)
		}
		for i := 0; i < len(s); i++ {
			if s[i] <= ' ' || s[i] >= 0x7f {
				t.Fatalf("accepted %q with byte %#x", s, s[i])
			}
		}
		lower := strings.ToLower(s)
		for _, ext := range windowsExecExt {
			if strings.HasSuffix(lower, ext) {
				t.Fatalf("accepted %q with %s", s, ext)
			}
		}
		if isWindowsDeviceName(s) {
			t.Fatalf("accepted device name %q", s)
		}
	})
}

func FuzzCheckText(f *testing.F) {
	for _, s := range []string{"", "plain text", "a\nb", "bidi‮", "日本語", "\xff", "tag\U000E0041"} {
		f.Add(s, 200)
	}
	f.Add("abc", 2)
	f.Add("abc", -5)
	f.Fuzz(func(t *testing.T, s string, max int) {
		err := CheckText(s, max)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %v does not match ErrInvalid", err)
			}
			msg := err.Error()
			for _, r := range msg {
				if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == ' ' || r == ' ' {
					t.Fatalf("raw %U in error message %q", r, msg)
				}
			}
			return
		}
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
			t.Fatalf("accepted %q with max %d", s, max)
		}
		for _, r := range s {
			if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co) || r&0xFFFE == 0xFFFE || r >= 0xFDD0 && r <= 0xFDEF {
				t.Fatalf("accepted %q with %U", s, r)
			}
		}
	})
}
