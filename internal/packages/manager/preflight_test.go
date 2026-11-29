package manager

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const probeTag = "envmgr_preflightprobe"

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

// publishes reports a workflow that publishes a release.
func publishes(src string) bool {
	return strings.Contains(src, "gh release") || strings.Contains(src, "action-gh-release") ||
		strings.Contains(src, "goreleaser") || regexp.MustCompile(`(?m)^\s*tags:`).MatchString(src)
}

var scriptRef = regexp.MustCompile(`scripts/[A-Za-z0-9_./-]+`)

// TestReleaseNeverHasTheProbeTag: no workflow that publishes releases, no
// script it runs, and neither the Makefile nor the package script mentions
// the tag that treats unproven preflights as proven.
func TestReleaseNeverHasTheProbeTag(t *testing.T) {
	root := moduleRoot(t)
	var flows []string
	for _, pat := range []string{"*.yml", "*.yaml"} {
		m, err := filepath.Glob(filepath.Join(root, ".github", "workflows", pat))
		if err != nil {
			t.Fatal(err)
		}
		flows = append(flows, m...)
	}
	sawRelease := false
	check := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if strings.Contains(string(data), probeTag) {
			t.Errorf("%s mentions %s, but it builds or publishes release binaries", path, probeTag)
		}
	}
	for _, f := range flows {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		if !publishes(src) {
			continue
		}
		if filepath.Base(f) == "release.yml" {
			sawRelease = true
		}
		check(f)
		for _, ref := range scriptRef.FindAllString(src, -1) {
			p := filepath.Join(root, filepath.FromSlash(strings.TrimRight(ref, ".")))
			if _, err := os.Stat(p); err == nil {
				check(p)
			}
		}
	}
	if !sawRelease {
		t.Fatalf("no release.yml that publishes releases among %d workflows: is the test still looking in the right place?", len(flows))
	}
	check(filepath.Join(root, "Makefile"))
	check(filepath.Join(root, "scripts", "package.sh"))
}

// TestProbeTagFiles: the tag is set in exactly one file, which only a build
// with the tag compiles; the default file says false.
// readLF reads a source file with CRLF line ends turned into LF (a Windows
// checkout).
func readLF(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// TestProbeTagFiles: the tag is set in exactly one file, which only a build
// with the tag compiles; the default file says false.
func TestProbeTagFiles(t *testing.T) {
	off := readLF(t, "preflight_release.go")
	on := readLF(t, "preflight_probe.go")
	if !strings.HasPrefix(off, "//go:build !"+probeTag+"\n") || !strings.Contains(off, "const preflightProbeBuild = false") {
		t.Errorf("preflight_release.go must start with //go:build !%s and set false", probeTag)
	}
	if !strings.HasPrefix(on, "//go:build "+probeTag+"\n") || !strings.Contains(on, "const preflightProbeBuild = true") {
		t.Errorf("preflight_probe.go must start with //go:build %s and set true", probeTag)
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "preflight_release.go" || f == "preflight_probe.go" {
			continue
		}
		src := readLF(t, f)
		if regexp.MustCompile(`(?m)^const preflightProbeBuild|preflightProbeBuild\s*=`).MatchString(src) {
			t.Errorf("%s sets preflightProbeBuild", f)
		}
		if regexp.MustCompile(`PreflightProven\s*=\s*true`).MatchString(src) {
			t.Errorf("%s proves a preflight; that belongs in the change whose container test shows it working", f)
		}
	}
}
