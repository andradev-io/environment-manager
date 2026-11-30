package packages

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

const copied = `version: 1
# kept comment
origin: {ref: "hub:ana/work", ownerId: 123}
description: ana's work machine
prefer:
  linux: [native, nix]
groups:
  base: [git, ripgrep]
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
    - node: {os: [darwin], arch: [arm64]}
`

func TestAdoptNeedsATerminal(t *testing.T) {
	w := newWorld(t)
	p := writeFile(t, filepath.Join(w.home, pkgfile.FileName), copied)
	w.terminal = false
	r := w.run("packages", "adopt")
	if r.code != 2 || !strings.Contains(r.msg(), "terminal") || w.asked != 0 {
		t.Fatalf("no terminal: %d %q asked %d", r.code, r.msg(), w.asked)
	}
	for _, flag := range []string{"--yes", "--expect-plan=x", "--catalog=x.json", "-y", "--force"} {
		w.terminal = true
		r := w.run("packages", "adopt", flag)
		if r.code != 2 || w.asked != 0 || !strings.Contains(r.msg(), "a person reads the file and answers") {
			t.Fatalf("%s: %d %q", flag, r.code, r.msg())
		}
	}
	if got, _ := os.ReadFile(p); string(got) != copied {
		t.Fatal("file changed")
	}
}

func TestAdoptNo(t *testing.T) {
	w := newWorld(t)
	p := writeFile(t, filepath.Join(w.home, pkgfile.FileName), copied)
	for _, ans := range []error{nil, prompt.ErrEndOfInput, prompt.ErrQuit} {
		ans := ans
		w.answer = func() (bool, error) { return false, ans }
		r := w.run("packages", "adopt")
		if r.code != 0 || !strings.Contains(r.stdout, "Not adopted") {
			t.Fatalf("no (%v): %d %q %q", ans, r.code, r.msg(), r.stdout)
		}
	}
	if got, _ := os.ReadFile(p); string(got) != copied {
		t.Fatal("file changed on no")
	}
}

func TestAdoptReviewAndYes(t *testing.T) {
	w := newWorld(t)
	p := writeFile(t, filepath.Join(w.home, pkgfile.FileName), copied)
	w.answer = func() (bool, error) { return true, nil }
	r := w.run("packages", "adopt")
	if r.code != 0 || !strings.Contains(r.stdout, "Adopted "+p) || !strings.Contains(r.stdout, "line 3") {
		t.Fatalf("yes: %d %q\n%s", r.code, r.msg(), r.stdout)
	}
	review := r.stderr
	t.Logf("review:\n%s", review)
	for _, want := range []string{
		`ref       "hub:ana/work"`, "owner id  123", "removes line 3", `origin: {ref: "hub:ana/work", ownerId: 123}`,
		"1 comment line kept but not shown",
		"description: ana's work machine", "linux: native, nix",
		"base (2 items)", "work (2 items)", "git  (line 8)", "my-tool  (line 10)",
		"your id for apt: my-tool-pkg", "binaries: mytool",
		"install with apt, id my-tool-pkg (from your file)", "command: sudo /usr/bin/apt-get install --no-remove -y -- my-tool-pkg",
		"os: darwin", "arch: arm64", "here: skipped",
		"here: present: /usr/bin/git",
		"Machine: linux/amd64, ubuntu 26.04", "Managers: apt",
		"installs nothing and approves nothing", "Adopt this file as your own? [y/N]",
		"removes its origin line 3 (ref \"hub:ana/work\", owner id 123) and makes it your own.\n  Adopt this file",
	} {
		if !strings.Contains(review, want) {
			t.Errorf("review lacks %q:\n%s", want, review)
		}
	}
	if strings.Contains(r.stdout, "hub:ana") {
		t.Error("review on stdout")
	}
	got, _ := os.ReadFile(p)
	if string(got) != strings.Replace(copied, "origin: {ref: \"hub:ana/work\", ownerId: 123}\n", "", 1) {
		t.Fatalf("after:\n%s", got)
	}
	if r := w.run("packages", "adopt"); r.code != 0 || !strings.Contains(r.stdout, "nothing to adopt") {
		t.Fatalf("again: %d %q %q", r.code, r.msg(), r.stdout)
	}
}

func TestAdoptRefusesAFileChangedWhileShown(t *testing.T) {
	w := newWorld(t)
	p := writeFile(t, filepath.Join(w.home, pkgfile.FileName), copied)
	changed := strings.Replace(copied, "ripgrep", "ripgrep, jq", 1)
	w.answer = func() (bool, error) {
		writeFile(t, p, changed)
		return true, nil
	}
	r := w.run("packages", "adopt")
	if r.code != 1 || !strings.Contains(r.msg(), "changed since it was shown") {
		t.Fatalf("changed: %d %q", r.code, r.msg())
	}
	if got, _ := os.ReadFile(p); string(got) != changed {
		t.Fatal("changed file overwritten")
	}
	if names := listDir(t, w.home); len(names) != 1 {
		t.Fatalf("left behind: %v", names)
	}
}

func TestAdoptInvalid(t *testing.T) {
	w := newWorld(t)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), "version: 1\norigin: {ref: \"hub:a\"}\ngroups:\n  base: git\n")
	if r := w.run("packages", "adopt"); r.code != 1 || w.asked != 0 {
		t.Fatalf("invalid: %d %q", r.code, r.msg())
	}
	f := writeFile(t, filepath.Join(t.TempDir(), "x.yaml"), copied)
	w.answer = func() (bool, error) { return false, errors.New("terminal gone") }
	if r := w.run("packages", "adopt", "--file", f); r.code != 1 {
		t.Fatalf("read error: %d", r.code)
	}
}

// The review shows every field of the parsed file: a field added to
// pkgfile's types fails here until the review shows it.
func TestReviewCoversEveryField(t *testing.T) {
	known := map[reflect.Type][]string{
		reflect.TypeOf(pkgfile.File{}):       {"Version", "Description", "Origin", "Effective", "Prefer", "Groups"},
		reflect.TypeOf(pkgfile.Group{}):      {"Name", "Items"},
		reflect.TypeOf(pkgfile.Item{}):       {"Name", "OS", "Arch", "Distro", "Via", "Map", "Binaries", "Line"},
		reflect.TypeOf(pkgfile.Mapping{}):    {"ID", "Bucket"},
		reflect.TypeOf(pkgfile.FileOrigin{}): {"Ref", "OwnerID"},
	}
	for typ, fields := range known {
		var got []string
		for i := 0; i < typ.NumField(); i++ {
			got = append(got, typ.Field(i).Name)
		}
		if strings.Join(got, ",") != strings.Join(fields, ",") {
			t.Errorf("%s has fields %v; the adopt review shows %v: show the new field, then update this list", typ, got, fields)
		}
	}
}

// Text that is not plain is shown quoted, never raw.
func TestReviewIsSafe(t *testing.T) {
	bad := "x\x1b[2J\u202ey"
	f := &pkgfile.File{Version: 1, Description: bad, Effective: pkgfile.Private,
		Prefer: map[string][]string{bad: {bad}},
		Groups: []pkgfile.Group{{Name: bad, Items: []pkgfile.Item{{Name: bad, OS: []string{bad}, Via: pkgid.Manager(bad),
			Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Manager(bad): {ID: bad, Bucket: bad}}, Binaries: []string{bad}}}}}}
	cmd := &manager.Command{Path: bad, Args: []string{bad}, Env: []string{bad}, Notes: []string{bad}}
	p := plan.Plan{Machine: platform.Machine{OS: bad, Arch: bad}, Entries: []plan.Entry{{Name: bad, Status: plan.Install, Manager: pkgid.Manager(bad), ID: bad,
		Action: &plan.Action{Kind: plan.ActionCommand, Command: cmd}, Manual: []catalog.Manual{{Note: bad, URL: bad}}}}}
	a := &ipkg.Adoption{Location: pkgfile.Location{Path: bad}, File: f, OriginRef: bad, OriginText: bad, Notes: []string{bad},
		Plans: []plan.Plan{p}, Header: plan.Plan{Machine: platform.Machine{OS: "linux", Arch: "amd64"}}}
	out, err := renderReview(a)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x202e) {
		t.Fatalf("raw control text in the review:\n%q", out)
	}
	// An action of an unknown kind cannot be shown: refused.
	p.Entries[0].Action.Kind = "release"
	a.Plans = []plan.Plan{p}
	if _, err := renderReview(a); err == nil {
		t.Fatal("unknown action kind shown")
	}
	// An item without its entry cannot be shown: refused.
	p.Entries = nil
	a.Plans = []plan.Plan{p}
	if _, err := renderReview(a); err == nil {
		t.Fatal("missing entry accepted")
	}
}

// Typed-ahead input is discarded after the review and before the question;
// when that fails, no answer is taken and nothing changes.
func TestAdoptDiscardsTypedAheadInput(t *testing.T) {
	w := newWorld(t)
	p := writeFile(t, filepath.Join(w.home, pkgfile.FileName), copied)
	w.answer = func() (bool, error) { return true, nil }
	w.discardErr = prompt.ErrStaleInput
	r := w.run("packages", "adopt")
	if r.code != 2 || w.asked != 0 || !strings.Contains(r.msg(), "not asked") {
		t.Fatalf("discard failed: %d %q asked %d", r.code, r.msg(), w.asked)
	}
	if got, _ := os.ReadFile(p); string(got) != copied {
		t.Fatal("file changed")
	}
	w.discardErr = nil
	r = w.run("packages", "adopt")
	if r.code != 0 || !w.sawReview || w.discards != 2 || w.asked != 1 {
		t.Fatalf("discard order: code %d review %v discards %d asked %d", r.code, w.sawReview, w.discards, w.asked)
	}
}
