package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages"
)

const ciTag = "envmgr_catalogci"

// catalogRequest names jq from a --catalog copy of the built-in index.
func catalogRequest(t *testing.T) packages.Request {
	index, err := os.ReadFile(filepath.Join("..", "catalog", "builtin", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(cat, index, 0o600); err != nil {
		t.Fatal(err)
	}
	return packages.Request{Names: []string{"jq"}, CatalogPath: cat}
}

// ciRun prepares --yes --catalog with or without CI=true.
func ciRun(t *testing.T, ci bool) (*world, *Prepared) {
	w := debianWorld(t)
	w.m.noPassword = true
	if ci {
		w.svc.Environ = append(w.svc.Environ, "CI=true")
	}
	return w, w.prepare(catalogRequest(t), Options{Unattended: true, AcceptAgreements: true})
}

// In every build, --expect-plan with --catalog stays refused, and someone
// else's file runs nothing unattended, CI or not.
func TestCatalogCIBuildNeverLiftsTheOtherRules(t *testing.T) {
	w := debianWorld(t)
	w.svc.Environ = append(w.svc.Environ, "CI=true")
	_, err := w.host.Prepare(context.Background(), w.svc, catalogRequest(t), Options{ExpectPlan: strings.Repeat("a", 64)})
	if !errors.Is(err, ErrNeedsReview) {
		t.Errorf("--expect-plan --catalog: %v", err)
	}
	p := w.prepare(w.file(originFile, "base"), Options{Unattended: true})
	if len(p.Steps()) != 0 {
		t.Errorf("someone else's file runs unattended under CI: %q", argvs(p))
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not found at %s: %v", root, err)
	}
	return root
}

func publishes(src string) bool {
	return strings.Contains(src, "gh release") || strings.Contains(src, "action-gh-release") ||
		strings.Contains(src, "goreleaser") || regexp.MustCompile(`(?m)^\s*tags:`).MatchString(src)
}

var scriptRef = regexp.MustCompile(`scripts/[A-Za-z0-9_./-]+`)

// TestReleaseNeverHasTheCatalogCITag: no workflow that publishes releases,
// no script it runs, and neither the Makefile nor the package and install
// scripts mention the tag that allows --yes with --catalog.
func TestReleaseNeverHasTheCatalogCITag(t *testing.T) {
	root := moduleRoot(t)
	var flows []string
	for _, pat := range []string{"*.yml", "*.yaml"} {
		m, err := filepath.Glob(filepath.Join(root, ".github", "workflows", pat))
		if err != nil {
			t.Fatal(err)
		}
		flows = append(flows, m...)
	}
	check := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if strings.Contains(string(data), ciTag) {
			t.Errorf("%s mentions %s, but it builds or publishes release binaries", path, ciTag)
		}
	}
	sawRelease := false
	for _, f := range flows {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		if !publishes(src) {
			continue
		}
		sawRelease = sawRelease || filepath.Base(f) == "release.yml"
		check(f)
		for _, ref := range scriptRef.FindAllString(src, -1) {
			p := filepath.Join(root, filepath.FromSlash(strings.TrimRight(ref, ".")))
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				check(p)
			}
		}
	}
	if !sawRelease {
		t.Fatalf("no release.yml that publishes releases among %d workflows: is the test still looking in the right place?", len(flows))
	}
	for _, f := range []string{"Makefile", "scripts/package.sh", "scripts/install.sh", "scripts/install.ps1"} {
		check(filepath.Join(root, filepath.FromSlash(f)))
	}
}

// The tag is set in exactly one file, which only a build with the tag
// compiles; the default file says false.
func TestCatalogCITagFiles(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	off, on := read("catalogci_off.go"), read("catalogci.go")
	if !strings.HasPrefix(off, "//go:build !"+ciTag+"\n") || !strings.Contains(off, "const catalogCIBuild = false") {
		t.Error("catalogci_off.go must start with //go:build !envmgr_catalogci and set false")
	}
	if !strings.HasPrefix(on, "//go:build "+ciTag+"\n") || !strings.Contains(on, "const catalogCIBuild = true") {
		t.Error("catalogci.go must start with //go:build envmgr_catalogci and set true")
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "catalogci.go" || f == "catalogci_off.go" {
			continue
		}
		if regexp.MustCompile(`(?m)^const catalogCIBuild|catalogCIBuild\s*=[^=]`).MatchString(read(f)) {
			t.Errorf("%s sets catalogCIBuild", f)
		}
	}
}
