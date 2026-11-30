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
// the tag that treats every preflight as proven.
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

// provenConst matches a line that sets one of the *PreflightProven constants.
var provenConst = regexp.MustCompile(`(?m)^\s*(\w*PreflightProven)\s*=\s*(\w+)\s*$`)

// TestProbeTagFiles: the tag is set in exactly one file, which only a build
// with the tag compiles; the default file says false. The proven state of
// the preflights lives in preflight.go only, which every build compiles: apt,
// dnf and pacman are set true there (proven by the container jobs on
// 2026-11-29), and no other file, the tag files included, sets them.
func TestProbeTagFiles(t *testing.T) {
	off := readLF(t, "preflight_release.go")
	on := readLF(t, "preflight_probe.go")
	if !strings.HasPrefix(off, "//go:build !"+probeTag+"\n") || !strings.Contains(off, "const preflightProbeBuild = false") {
		t.Errorf("preflight_release.go must start with //go:build !%s and set false", probeTag)
	}
	if !strings.HasPrefix(on, "//go:build "+probeTag+"\n") || !strings.Contains(on, "const preflightProbeBuild = true") {
		t.Errorf("preflight_probe.go must start with //go:build %s and set true", probeTag)
	}
	for _, src := range []string{off, on} {
		if regexp.MustCompile(`PreflightProven\s*=`).MatchString(src) {
			t.Error("a probe tag file sets a *PreflightProven constant; only preflight.go may")
		}
	}

	// preflight.go has no build tag and sets exactly these, each to true.
	pf := readLF(t, "preflight.go")
	if strings.HasPrefix(pf, "//go:build") {
		t.Error("preflight.go has a build constraint; every build must compile it")
	}
	want := map[string]bool{"aptPreflightProven": true, "dnfPreflightProven": true, "pacmanPreflightProven": true}
	got := map[string]string{}
	for _, m := range provenConst.FindAllStringSubmatch(pf, -1) {
		got[m[1]] = m[2]
	}
	for name := range want {
		if got[name] != "true" {
			t.Errorf("preflight.go sets %s = %q, want true", name, got[name])
		}
	}
	for name := range got {
		if !want[name] {
			t.Errorf("preflight.go sets %s, which this test does not know", name)
		}
	}
	if !aptPreflightProven || !dnfPreflightProven || !pacmanPreflightProven {
		t.Error("a *PreflightProven constant is false")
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
		if f != "preflight.go" && regexp.MustCompile(`PreflightProven\s*=`).MatchString(src) {
			t.Errorf("%s sets a *PreflightProven constant; only preflight.go may", f)
		}
	}
}
