package packages

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
)

// A copy with a mapping added: it fails a normal parse, but can be
// reviewed and adopted.
const copiedWithMapping = "version: 1\r\n# my notes\r\norigin: {ref: \"hub:ana/work\", ownerId: 123}  # copied\r\nprefer:\r\n  linux: [native, release]\r\ngroups:\r\n  base: [git, ripgrep]\r\n  work:\r\n    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}\r\n    - node: {os: [darwin]}\r\n"

func TestPrepareAndCommitAdopt(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), copiedWithMapping)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(f, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	a, err := s.PrepareAdopt(bg, f)
	if err != nil {
		t.Fatal(err)
	}
	if a.OriginRef != "hub:ana/work" || a.OwnerID != 123 || a.OriginLine != 3 || a.OriginText != `origin: {ref: "hub:ana/work", ownerId: 123}  # copied` {
		t.Fatalf("origin %q %d line %d %q", a.OriginRef, a.OwnerID, a.OriginLine, a.OriginText)
	}
	if a.Comments != 1 {
		t.Fatalf("comments %d", a.Comments)
	}
	if a.File.Effective != pkgfile.Private || a.File.Origin != nil || len(a.Plans) != 2 {
		t.Fatalf("file %+v plans %d", a.File, len(a.Plans))
	}
	work := a.Plans[1]
	var tool, docker plan.Entry
	for _, e := range work.Entries {
		switch e.Name {
		case "my-tool":
			tool = e
		case "node":
			docker = e
		}
	}
	if tool.Status != plan.Install || tool.Source != plan.SourceFile || tool.Action == nil {
		t.Fatalf("my-tool = %+v", tool)
	}
	if docker.Status != plan.Skipped {
		t.Fatalf("node = %+v", docker)
	}
	if a.Header.ThirdParty {
		t.Fatal("the adopted file is still someone else's")
	}

	if err := a.Commit(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(f)
	want := strings.Replace(copiedWithMapping, "origin: {ref: \"hub:ana/work\", ownerId: 123}  # copied\r\n", "", 1)
	if string(got) != want {
		t.Fatalf("after adopt:\n%q\nwant\n%q", got, want)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(f)
		if fi.Mode().Perm() != 0o640 {
			t.Fatalf("mode %v", fi.Mode().Perm())
		}
	}
	// No temporary file is left behind.
	entries, _ := os.ReadDir(filepath.Dir(f))
	if len(entries) != 1 {
		t.Fatalf("folder holds %d entries", len(entries))
	}
	// The file now plans as the person's own, and the same as the review.
	p, _, err := s.Plan(bg, Request{File: f, Policy: pkgfile.Private}, manager.Mode{})
	if err != nil || p.ThirdParty {
		t.Fatalf("after adopt: %v %v", p.ThirdParty, err)
	}
	if _, err := s.PrepareAdopt(bg, f); !errors.Is(err, pkgfile.ErrNothingToAdopt) {
		t.Fatalf("second adopt: %v", err)
	}
}

func TestAdoptRefusesAChangedFile(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), originFile)
	a, err := s.PrepareAdopt(bg, f)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(originFile, "ripgrep", "ripgrep, jq", 1)
	writeFile(t, f, changed)
	if err := a.Commit(); !errors.Is(err, ErrChanged) {
		t.Fatalf("commit of a changed file: %v", err)
	}
	if got, _ := os.ReadFile(f); string(got) != changed {
		t.Fatal("changed file was overwritten")
	}

	// A change between the two checks (after the temp file was written) is
	// caught by the second one.
	writeFile(t, f, originFile)
	a, err = s.PrepareAdopt(bg, f)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	inner := a.read
	a.read = func(l pkgfile.Location) ([]byte, error) {
		calls++
		if calls == 2 {
			writeFile(t, f, changed)
		}
		return inner(l)
	}
	if err := a.Commit(); !errors.Is(err, ErrChanged) {
		t.Fatalf("late change: %v", err)
	}
	if got, _ := os.ReadFile(f); string(got) != changed {
		t.Fatal("late change was overwritten")
	}
	entries, _ := os.ReadDir(filepath.Dir(f))
	if len(entries) != 1 {
		t.Fatalf("temporary file left: %d entries", len(entries))
	}
}

func TestAdoptRefusals(t *testing.T) {
	s, _ := testService(t)
	dir := t.TempDir()
	plain := writeFile(t, filepath.Join(dir, "plain.yaml"), privateFile)
	if _, err := s.PrepareAdopt(bg, plain); !errors.Is(err, pkgfile.ErrNothingToAdopt) {
		t.Fatalf("no origin: %v", err)
	}
	bad := writeFile(t, filepath.Join(dir, "bad.yaml"), "version: 1\norigin: {ref: \"hub:a\"}\ngroups:\n  base: [git\n")
	if _, err := s.PrepareAdopt(bg, bad); !errors.Is(err, pkgfile.ErrInvalid) {
		t.Fatalf("invalid: %v", err)
	}
	target := writeFile(t, filepath.Join(dir, "target.yaml"), originFile)
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Logf("symlink case skipped: %v", err)
	} else {
		if _, err := s.PrepareAdopt(bg, link); err == nil || !strings.Contains(err.Error(), "link") {
			t.Fatalf("symlink: %v", err)
		}
	}
	if got, _ := os.ReadFile(target); !bytes.Equal(got, []byte(originFile)) {
		t.Fatal("target changed")
	}
}

func TestAdoptLocatedFile(t *testing.T) {
	s, _ := testService(t)
	p := writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), originFile)
	a, err := s.PrepareAdopt(bg, "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Location.Path != p {
		t.Fatalf("located %s", a.Location.Path)
	}
	if err := a.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); strings.Contains(string(got), "origin") {
		t.Fatal("origin still there")
	}
}

func TestAdoptRefusesAReadOnlyFile(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), originFile)
	if err := os.Chmod(f, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(f, 0o644)
	if _, err := s.PrepareAdopt(bg, f); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only: %v", err)
	}
}
