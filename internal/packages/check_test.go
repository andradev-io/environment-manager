package packages

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
)

func TestCheckPrivate(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), privateFile+"  extra: [ripgrp]\n")
	rep, err := s.Check(bg, CheckRequest{File: f})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Parsed || rep.Effective != pkgfile.Private || rep.Groups != 3 || rep.Items != 4 {
		t.Fatalf("report %+v", rep)
	}
	if len(rep.Problems) != 0 || len(rep.Unknown) != 1 || !strings.Contains(rep.Unknown[0], `"ripgrep"`) || rep.OK() {
		t.Fatalf("unknown %q problems %q", rep.Unknown, rep.Problems)
	}

	// The origin key still lowers trust: a mapping names adopt.
	o := writeFile(t, filepath.Join(t.TempDir(), "o.yaml"), originFile+"  work:\n    - x: {apt: x}\n")
	rep, err = s.Check(bg, CheckRequest{File: o})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "adopt") {
		t.Fatalf("problems %q", rep.Problems)
	}
	if _, err := s.Check(bg, CheckRequest{}); !errors.Is(err, pkgfile.ErrNoFile) {
		t.Fatalf("no file: %v", err)
	}
}

func TestCheckPublicListsEveryReason(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), `version: 1
origin: {ref: "hub:ana/work"}
# a comment
groups:
  base: [git, not-a-package]
`)
	rep, err := s.Check(bg, CheckRequest{File: f, Public: true})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(rep.Problems, "\n")
	for _, want := range []string{"origin", "comment", `"not-a-package"`} {
		if !strings.Contains(all, want) {
			t.Errorf("no reason about %s in %q", want, rep.Problems)
		}
	}
	if rep.OK() {
		t.Fatal("public check passed")
	}

	ok := writeFile(t, filepath.Join(t.TempDir(), "ok.yaml"), "version: 1\ngroups:\n  base: [git, jq]\n")
	rep, err = s.Check(bg, CheckRequest{File: ok, Public: true})
	if err != nil || !rep.OK() {
		t.Fatalf("clean file: %+v %v", rep, err)
	}
	// A mapping in a public file is a reason too, and its name is checked.
	m := writeFile(t, filepath.Join(t.TempDir(), "m.yaml"), privateFile)
	rep, _ = s.Check(bg, CheckRequest{File: m, Public: true})
	all = strings.Join(rep.Problems, "\n")
	if !strings.Contains(all, `"my-tool"`) {
		t.Fatalf("mapped name not reported: %q", rep.Problems)
	}
}

// A copy with origin and a mapping: every reason is listed, in words for a
// publisher (not "run adopt"), unknown names included.
func TestCheckPublicOriginAndMapping(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), originFile+"  work:\n    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}\n    - nosuch\n")
	rep, err := s.Check(bg, CheckRequest{File: f, Public: true})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(rep.Problems, "\n")
	for _, want := range []string{"origin", `line 6: package "my-tool" gives its own apt id`, `"my-tool" names its own binaries`, `line 6: package "my-tool" is not in the catalog`, `line 7: package "nosuch" is not in the catalog`} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "adopt") {
		t.Errorf("a publisher is told to adopt:\n%s", all)
	}
}
