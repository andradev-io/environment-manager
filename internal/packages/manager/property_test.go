package manager

import (
	"errors"
	"math/rand"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// fixedFlags restates, per manager, every constant argument section 3.5
// allows. Anything else in an argv must be derived from the input.
var fixedFlags = map[pkgid.Manager][]string{
	pkgid.Apt:      {"install", "--no-remove", "-y", "--"},
	pkgid.Dnf:      {"install", "-y", "--"},
	pkgid.Pacman:   {"-S", "--needed", "--noconfirm", "--"},
	pkgid.Brew:     {"install", "--formula"},
	pkgid.BrewCask: {"install", "--cask"},
	pkgid.Winget: {"install", "--id", "--exact", "--source", "winget", "--no-upgrade", "--silent",
		"--disable-interactivity", "--accept-package-agreements", "--accept-source-agreements"},
	pkgid.Scoop:   {"-NoProfile", "-NonInteractive", "-File", "install"},
	pkgid.Choco:   {"install", "--no-progress", "-y"},
	pkgid.Nix:     {"--extra-experimental-features", "nix-command flakes", "profile", "install"},
	pkgid.Flatpak: {"install", "--user", "--system", "-y", "--noninteractive", "flathub"},
}

// derived returns the arguments a driver builds from the source.
func derived(m pkgid.Manager, s catalog.Source) string {
	switch m {
	case pkgid.Scoop:
		return s.Bucket + "/" + s.ID
	case pkgid.Nix:
		return "nixpkgs#" + s.ID
	}
	return s.ID
}

// alphabet mixes the characters ids use with every hostile one.
const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" +
	".-_+@" + "/\\:=#%!^&|<>*?[]{}();$'\"`,~ \t\n\x00\x1b" + "é‮"

func randomString(r *rand.Rand, max int) string {
	n := 1 + r.Intn(max)
	rs := []rune(alphabet)
	var b strings.Builder
	for i := 0; i < n; i++ {
		// Favour the plain characters so that many strings are valid ids.
		if r.Intn(4) == 0 {
			b.WriteRune(rs[r.Intn(len(rs))])
		} else {
			b.WriteRune(rs[r.Intn(62+5)])
		}
	}
	return b.String()
}

// TestPropertyArgv: for random ids and buckets in every mode, Install builds
// a command exactly when every check passes, and then every argument is
// either a constant of section 3.5, the detected path, or the one argument
// derived from the source, which never starts with '-' and holds no refused
// character (beyond the '/' and '#' envmgr adds itself and the '@' that
// pacman and brew ids may hold).
func TestPropertyArgv(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	valid := 0
	for i := 0; i < 20000; i++ {
		m := pkgid.All()[r.Intn(len(pkgid.All()))]
		s := catalog.Source{ID: randomString(r, 24)}
		if r.Intn(3) == 0 {
			s.ID = strings.ReplaceAll(s.ID, " ", "")
			s.ID = "a" + s.ID // more valid shapes
		}
		if m == pkgid.Scoop {
			s.Bucket = []string{"main", "extras", randomString(r, 8)}[r.Intn(3)]
		}
		if m == pkgid.Flatpak || m == pkgid.Winget {
			if r.Intn(2) == 0 {
				s.ID = "org.example." + s.ID
			}
		}
		nm := modes[r.Intn(len(modes))]
		info := infos[m]
		c, err := driver(t, m).Install(info, s, nm.mode)

		_, denied := pkgid.Denied(m, s.ID)
		wantOK := pkgid.CheckID(m, s.ID) == nil && !denied && nm.mode.Check() == nil
		if m == pkgid.Scoop {
			wantOK = wantOK && pkgid.CheckBucket(s.Bucket) == nil && HasBucket(info, s.Bucket)
		}
		if (err == nil) != wantOK {
			t.Fatalf("%s %q bucket %q %s: err = %v, want ok %v", m, s.ID, s.Bucket, nm.name, err, wantOK)
		}
		if err != nil {
			if !errors.Is(err, ErrUnsafe) && !errors.Is(err, ErrUnavailable) {
				t.Fatalf("%s %q: error %v matches neither sentinel", m, s.ID, err)
			}
			continue
		}
		valid++
		d := derived(m, s)
		count := 0
		for _, a := range c.Args {
			switch {
			case a == d:
				count++
				checkDerived(t, m, s, a)
			case a == info.Path:
			case contains(fixedFlags[m], a):
			default:
				t.Fatalf("%s %q %s: argument %q is neither a constant nor derived (%q)", m, s.ID, nm.name, a, c.Args)
			}
		}
		if count != 1 {
			t.Fatalf("%s %q: the derived argument appears %d times in %q", m, s.ID, count, c.Args)
		}
		if strings.HasPrefix(c.Path, "-") || c.Path == "" {
			t.Fatalf("%s: path %q", m, c.Path)
		}
	}
	if valid < 1000 {
		t.Fatalf("only %d valid cases: the generator is too hostile to test the built argv", valid)
	}
}

func checkDerived(t *testing.T, m pkgid.Manager, s catalog.Source, a string) {
	t.Helper()
	if strings.HasPrefix(a, "-") {
		t.Fatalf("%s: derived argument %q starts with '-'", m, a)
	}
	allowed := map[rune]bool{}
	switch m {
	case pkgid.Scoop:
		allowed['/'] = true
	case pkgid.Nix:
		allowed['#'] = true
	case pkgid.Pacman, pkgid.Brew, pkgid.BrewCask:
		allowed['@'] = true
	}
	for _, c := range a {
		if c > 0x7e || c <= ' ' {
			t.Fatalf("%s: derived argument %q holds %q", m, a, c)
		}
		if strings.ContainsRune("/\\:=#@%!^&|<>*?[]{}();$'\"`,~", c) && !allowed[c] {
			t.Fatalf("%s: derived argument %q holds refused %q", m, a, c)
		}
	}
	if m == pkgid.Scoop && strings.Count(a, "/") != 1 {
		t.Fatalf("scoop argument %q has more than one '/'", a)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
