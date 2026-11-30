package catalog

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

var update = flag.Bool("update", false, "rewrite builtin/index.json from builtin/packages and builtin/retired.yaml")

const regenerate = "go test ./internal/packages/catalog -run TestBuiltinIndexUpToDate -update"

// buildBuiltin builds the built-in index from its source files.
func buildBuiltin(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("builtin", "retired.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	retired, err := ParseRetired(data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Build(os.DirFS(filepath.Join("builtin", "packages")), builtinMeta, retired)
	if err != nil {
		t.Fatalf("the built-in catalog does not build:\n%v", err)
	}
	return out
}

// lf undoes a CRLF checkout, so the comparison does not depend on it.
func lf(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

func TestBuiltinIndexUpToDate(t *testing.T) {
	got := buildBuiltin(t)
	path := filepath.Join("builtin", "index.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d bytes)", path, len(got))
		return
	}
	committed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(lf(committed), got) {
		t.Fatalf("%s is stale: regenerate it with\n  %s", path, regenerate)
	}
	if !bytes.Equal(lf(builtinIndex), got) {
		t.Fatalf("the embedded index differs from the built one; rebuild the test binary after\n  %s", regenerate)
	}
	if bytes.Contains(got, []byte("\r")) {
		t.Fatal("Build wrote a carriage return")
	}
}

func TestBuiltin(t *testing.T) {
	c := Builtin()
	if c.ID != "envmgr-builtin" || c.Revision != 1 || c.Schema != 1 {
		t.Fatalf("catalog %q revision %d schema %d", c.ID, c.Revision, c.Schema)
	}
	want := strings.Fields("git curl wget jq ripgrep fd bat fzf eza zoxide direnv starship neovim tmux zellij zsh unzip lazygit nushell gh age gopass uv go node yazi sops helm btop firefox gnupg")
	sort.Strings(want)
	var got []string
	for name := range c.Packages {
		got = append(got, name)
	}
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("packages:\n got %v\nwant %v", got, want)
	}
	// Each call is a copy.
	c.Packages["git"] = Package{}
	delete(c.Packages, "bat")
	again := Builtin()
	if again.Packages["git"].Homepage == "" || again.Packages["bat"].Name != "bat" {
		t.Fatal("Builtin returned shared state")
	}
	again.Packages["gopass"].Sources[pkgid.Dnf][0].When.MinVersion["fedora"] = "99"
	if Builtin().Packages["gopass"].Sources[pkgid.Dnf][0].When.MinVersion["fedora"] != "1" {
		t.Fatal("Builtin returned shared nested state")
	}
}

// TestBuiltinIDs: every id passes CheckID and is not denied, and every
// scoop bucket is allowed; checked on the catalog as ParseIndex returned it.
func TestBuiltinIDs(t *testing.T) {
	c := Builtin()
	n := 0
	for name, p := range c.Packages {
		if len(p.NeedsNewer) > 0 {
			t.Errorf("%s: needs newer: %v", name, p.NeedsNewer)
		}
		for m, list := range p.Sources {
			for _, s := range list {
				n++
				if err := pkgid.CheckID(m, s.ID); err != nil {
					t.Errorf("%s: %v", name, err)
				}
				if reason, denied := pkgid.Denied(m, s.ID); denied {
					t.Errorf("%s: %s id %s denied: %s", name, m, s.ID, reason)
				}
				if m == pkgid.Scoop && !allowedBuckets[s.Bucket] {
					t.Errorf("%s: scoop bucket %q", name, s.Bucket)
				}
				if m == pkgid.Flatpak {
					t.Errorf("%s: a flatpak id was not confirmed by the spike", name)
				}
			}
		}
	}
	if n < 150 {
		t.Fatalf("only %d sources", n)
	}
}

// TestBuiltinSection5 pins the entries section 5 of the plan prescribes.
func TestBuiltinSection5(t *testing.T) {
	c := Builtin()
	gp := c.Packages["gopass"]
	if _, ok := gp.Sources[pkgid.Apt]; ok {
		t.Error("gopass has an apt source")
	}
	dnf := gp.Sources[pkgid.Dnf]
	if len(dnf) != 1 || dnf[0].ID != "gopass" || len(dnf[0].When.MinVersion) != 1 || dnf[0].When.MinVersion["fedora"] != "1" {
		t.Errorf("gopass dnf: %+v", dnf)
	}
	if len(gp.Manual) != 1 || strings.Join(gp.Manual[0].When.Distro, ",") != "debian,ubuntu" || gp.Manual[0].URL != "https://www.gopass.pw/docs/setup" {
		t.Errorf("gopass manual: %+v", gp.Manual)
	}
	bat := c.Packages["bat"].Sources[pkgid.Apt]
	if len(bat) != 1 || strings.Join(bat[0].Binaries, ",") != "batcat" {
		t.Errorf("bat apt: %+v", bat)
	}
	gn := c.Packages["gnupg"]
	if len(gn.Sources) != 0 || len(gn.Manual) != 1 || strings.Join(gn.Binaries, ",") != "gpg" {
		t.Errorf("gnupg: %+v", gn)
	}
	if c.Packages["node"].Sources[pkgid.Winget][0].ID != "OpenJS.NodeJS.LTS" {
		t.Error("node winget is not the LTS id")
	}
}

// TestBuiltinSourcesAreStrict: every data file is a valid source file on its
// own, and the folder holds nothing else.
func TestBuiltinSourcesAreStrict(t *testing.T) {
	dir := filepath.Join("builtin", "packages")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseSourceFile(e.Name(), data); err != nil {
			t.Error(err)
		}
		if _, err := ParseSourceFile(e.Name(), bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))); err != nil {
			t.Errorf("CRLF: %v", err)
		}
	}
	if err := Validate(os.DirFS(dir), nil); err != nil {
		t.Fatal(err)
	}
}

// TestBuiltinDnfFedoraOnly: dnf ids were measured on Fedora only, so every
// built-in dnf source matches ID=fedora alone (minVersion fedora "1"), never
// a RHEL-family system that lists fedora in ID_LIKE.
func TestBuiltinDnfFedoraOnly(t *testing.T) {
	n := 0
	for name, p := range Builtin().Packages {
		for _, s := range p.Sources[pkgid.Dnf] {
			n++
			w := s.When
			if len(w.MinVersion) != 1 || w.MinVersion["fedora"] != "1" || w.Distro != nil || w.OS != nil || w.Arch != nil {
				t.Errorf("%s: dnf source %s is not limited to Fedora: %+v", name, s.ID, w)
			}
		}
	}
	if n < 20 {
		t.Fatalf("only %d dnf sources", n)
	}
}

// TestBuiltinBinaryOverrides pins the binary names looked for where a
// distribution renames the binary.
func TestBuiltinBinaryOverrides(t *testing.T) {
	c := Builtin()
	if b := c.Packages["fd"].Sources[pkgid.Apt]; len(b) != 1 || strings.Join(b[0].Binaries, ",") != "fdfind,fd" {
		t.Errorf("fd apt: %+v", b)
	}
	ff := c.Packages["firefox"].Sources[pkgid.Apt]
	if len(ff) != 2 || ff[0].ID != "firefox" || ff[0].Binaries != nil || ff[1].ID != "firefox-esr" || strings.Join(ff[1].Binaries, ",") != "firefox-esr,firefox" {
		t.Errorf("firefox apt: %+v", ff)
	}
}
