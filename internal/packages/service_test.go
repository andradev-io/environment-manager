package packages

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/shell"
)

var bg = context.Background()

func entry(t *testing.T, p plan.Plan, name string) plan.Entry {
	t.Helper()
	for _, e := range p.Entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no entry %s in %+v", name, p.Entries)
	return plan.Entry{}
}

func TestExplicitFileIsPublicUnlessTheCallerSaysPrivate(t *testing.T) {
	s, _ := testService(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "pk.yaml"), privateFile)

	// The zero Request policy is Public: a mapping is refused.
	_, _, err := s.Plan(bg, Request{File: f}, manager.Mode{})
	if !errors.Is(err, pkgfile.ErrInvalid) {
		t.Fatalf("zero policy: err = %v, want an invalid-file error", err)
	}
	p, _, err := s.Plan(bg, Request{File: f, Policy: pkgfile.Private, Origin: pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: f}}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if p.ThirdParty || p.NeedsReview() {
		t.Fatalf("private file: ThirdParty %v", p.ThirdParty)
	}
	e := entry(t, p, "my-tool")
	if e.Status != plan.Install || e.Source != plan.SourceFile || e.ID != "my-tool-pkg" {
		t.Fatalf("my-tool = %+v", e)
	}
	if p.FilePath == "" || p.FileHash != pkgfile.Hash([]byte(privateFile)) {
		t.Fatalf("file path %q hash %q", p.FilePath, p.FileHash)
	}
	if e := entry(t, p, "git"); e.Status != plan.Present || e.FoundAt != "/usr/bin/git" {
		t.Fatalf("git = %+v", e)
	}
}

func TestLocatedFileIsPrivateAndOriginLowersIt(t *testing.T) {
	s, _ := testService(t)
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), privateFile)
	p, _, err := s.Plan(bg, Request{}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if p.ThirdParty || p.FileOrigin.Kind != pkgfile.OriginHome {
		t.Fatalf("located: ThirdParty %v origin %+v", p.ThirdParty, p.FileOrigin)
	}

	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), originFile)
	for _, r := range []Request{{}, {File: filepath.Join(s.HomeDir, pkgfile.FileName), Policy: pkgfile.Private}} {
		p, _, err := s.Plan(bg, r, manager.Mode{})
		if err != nil {
			t.Fatal(err)
		}
		if !p.ThirdParty || p.FileOrigin.Ref != "hub:ana/work" || p.FileOrigin.OwnerID != 123 {
			t.Fatalf("origin file %+v: ThirdParty %v origin %+v", r, p.ThirdParty, p.FileOrigin)
		}
	}

	// A mapping added to the copy names adopt.
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), originFile+"  work:\n    - x: {apt: x}\n")
	_, _, err = s.Plan(bg, Request{}, manager.Mode{})
	if err == nil || !strings.Contains(err.Error(), "adopt") {
		t.Fatalf("mapping in origin file: %v", err)
	}
}

func TestNamesWithoutAFileUseTheCatalog(t *testing.T) {
	s, _ := testService(t)
	if _, _, err := s.Plan(bg, Request{}, manager.Mode{}); !errors.Is(err, pkgfile.ErrNoFile) {
		t.Fatalf("no file, no names: %v", err)
	}
	p, _, err := s.Plan(bg, Request{Names: []string{"ripgrep", "ripgrp"}}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if p.ThirdParty || p.FilePath != "" {
		t.Fatalf("no file: %+v", p)
	}
	if e := entry(t, p, "ripgrep"); e.Status != plan.Install || e.Manager != pkgid.Apt {
		t.Fatalf("ripgrep = %+v", e)
	}
	if e := entry(t, p, "ripgrp"); e.Status != plan.Unknown || !strings.Contains(e.Reason, `"ripgrep"`) {
		t.Fatalf("ripgrp = %+v", e)
	}
	// Groups need a file.
	if _, _, err := s.Plan(bg, Request{Groups: []string{"base"}}, manager.Mode{}); !errors.Is(err, pkgfile.ErrNoFile) {
		t.Fatalf("group without file: %v", err)
	}
}

func TestNamesAreLookedUpInTheFileFirst(t *testing.T) {
	s, _ := testService(t)
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), privateFile)
	p, _, err := s.Plan(bg, Request{Names: []string{"my-tool", "jq"}}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 2 {
		t.Fatalf("entries %+v", p.Entries)
	}
	if e := entry(t, p, "my-tool"); e.Source != plan.SourceFile {
		t.Fatalf("my-tool = %+v", e)
	}
	if e := entry(t, p, "jq"); e.Source != plan.SourceCatalog {
		t.Fatalf("jq = %+v", e)
	}

	// A file that was read counts for ThirdParty even when no name came
	// from it.
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), originFile)
	p, _, err = s.Plan(bg, Request{Names: []string{"jq"}}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.ThirdParty {
		t.Fatal("ThirdParty false for names with an origin file")
	}
}

func TestIgnoreFileReadsNoFile(t *testing.T) {
	s, _ := testService(t)
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), originFile)
	s.locate = func(string, string, string) (pkgfile.Location, error) {
		t.Fatal("located a file")
		return pkgfile.Location{}, nil
	}
	s.read = func(pkgfile.Location) ([]byte, error) { t.Fatal("read a file"); return nil, nil }
	s.readState = func(string, string) dotfilesState { t.Fatal("read the dotfiles state"); return dotfilesState{} }
	p, _, err := s.Plan(bg, Request{Names: []string{"git"}, IgnoreFile: true, BuiltinOnly: true}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if p.ThirdParty || p.FilePath != "" || len(p.Entries) != 1 {
		t.Fatalf("IgnoreFile plan %+v", p)
	}
	p, _, err = s.Plan(bg, Request{Names: []string{"git"}, IgnoreFile: true, Via: pkgid.Brew}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if e := entry(t, p, "git"); e.Status != plan.Blocked || e.Manager != pkgid.Brew {
		t.Fatalf("via brew = %+v", e)
	}
}

func TestRequestRefusals(t *testing.T) {
	s, _ := testService(t)
	hub := pkgfile.Origin{Kind: pkgfile.OriginHub, Ref: "hub:a/b"}
	content := []byte("version: 1\ngroups:\n  base: [git]\n")
	for name, r := range map[string]Request{
		"builtin with catalog":    {BuiltinOnly: true, CatalogPath: "x.json"},
		"content with file":       {Content: content, File: "x", Origin: hub},
		"content with ignore":     {Content: content, IgnoreFile: true, Names: []string{"git"}, Origin: hub},
		"content with builtin":    {Content: content, BuiltinOnly: true, Origin: hub},
		"content private":         {Content: content, Policy: pkgfile.Private, Origin: hub},
		"content other policy":    {Content: content, Policy: pkgfile.Policy(7), Origin: hub},
		"content unknown origin":  {Content: content},
		"content local origin":    {Content: content, Origin: pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: "/x"}},
		"content dotfiles origin": {Content: content, Origin: pkgfile.Origin{Kind: pkgfile.OriginDotfiles, Ref: "/x"}},
		"content hub without ref": {Content: content, Origin: pkgfile.Origin{Kind: pkgfile.OriginHub}},
		"ignore with file":        {IgnoreFile: true, File: "x", Names: []string{"git"}},
		"ignore with groups":      {IgnoreFile: true, Groups: []string{"base"}, Names: []string{"git"}},
		"ignore without names":    {IgnoreFile: true},
		"via unknown":             {Via: "zypper", Names: []string{"git"}},
		"via without names":       {Via: pkgid.Apt},
		"via with groups":         {Via: pkgid.Apt, Names: []string{"git"}, Groups: []string{"base"}},
		"target without os":       {Target: &Target{}},
	} {
		if _, _, err := s.Plan(bg, r, manager.Mode{}); !errors.Is(err, ErrRequest) {
			t.Errorf("%s: err = %v, want ErrRequest", name, err)
		}
	}
	// Empty content is an invalid file, not "no content".
	if _, _, err := s.Plan(bg, Request{Content: []byte{}, Origin: hub}, manager.Mode{}); !errors.Is(err, pkgfile.ErrInvalid) {
		t.Errorf("empty content: %v", err)
	}
}

func TestContentReadsNothingOnDisk(t *testing.T) {
	s, _ := testService(t)
	repo := t.TempDir()
	register(t, s.HomeDir, repo)
	// An identical file exists in the dotfiles repository: it must not be
	// read, located or counted.
	content := []byte("version: 1\ngroups:\n  base: [git, jq]\n")
	writeFile(t, filepath.Join(repo, pkgfile.FileName), string(content))
	keep := append([]byte(nil), content...)
	s.locate = func(string, string, string) (pkgfile.Location, error) {
		t.Fatal("located a file")
		return pkgfile.Location{}, nil
	}
	s.read = func(pkgfile.Location) ([]byte, error) { t.Fatal("read a file"); return nil, nil }
	s.readState = func(string, string) dotfilesState { t.Fatal("read the dotfiles state"); return dotfilesState{} }
	origin := pkgfile.Origin{Kind: pkgfile.OriginURL, Ref: "https://example.com/setup.yaml"}
	p, _, err := s.Plan(bg, Request{Content: content, Origin: origin}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.ThirdParty || !p.NeedsReview() || p.RepoFile || p.FilePath != "" || p.FileHash != pkgfile.Hash(content) || p.FileOrigin != origin {
		t.Fatalf("content plan: %+v", p)
	}
	if !bytes.Equal(content, keep) {
		t.Fatal("content was modified")
	}
	// A mapping is refused (Public).
	if _, _, err := s.Plan(bg, Request{Content: []byte(privateFile), Origin: origin}, manager.Mode{}); !errors.Is(err, pkgfile.ErrInvalid) {
		t.Fatalf("mapping in content: %v", err)
	}
}

func TestUnknownGroupListsTheGroups(t *testing.T) {
	s, _ := testService(t)
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), privateFile)
	_, _, err := s.Plan(bg, Request{Groups: []string{"dve"}}, manager.Mode{})
	if err == nil || !strings.Contains(err.Error(), `"base"`) || !strings.Contains(err.Error(), `"work"`) {
		t.Fatalf("unknown group: %v", err)
	}
}

func TestCatalogPath(t *testing.T) {
	s, _ := testService(t)
	idx := filepath.Join("plan", "testdata", "catalog.json")
	p, _, err := s.Plan(bg, Request{Names: []string{"git"}, CatalogPath: idx}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.LocalCatalog || !p.NeedsReview() {
		t.Fatalf("local catalog: %+v", p)
	}
	_, _, err = s.Plan(bg, Request{Names: []string{"git"}, CatalogPath: filepath.Join(t.TempDir(), "missing\x1b.json")}, manager.Mode{})
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) {
		t.Fatalf("missing catalog: %v", err)
	}
	bad := writeFile(t, filepath.Join(t.TempDir(), "bad.json"), `{"schema": 1, "schema": 2}`)
	if _, _, err := s.Plan(bg, Request{Names: []string{"git"}, CatalogPath: bad}, manager.Mode{}); err == nil {
		t.Fatal("bad catalog accepted")
	}
	if _, _, err := s.Plan(bg, Request{Names: []string{"git"}, CatalogPath: t.TempDir()}, manager.Mode{}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("folder as catalog: %v", err)
	}
}

func TestIgnoredDefaultIsNoted(t *testing.T) {
	s, _ := testService(t)
	repo := t.TempDir()
	register(t, s.HomeDir, repo)
	writeFile(t, filepath.Join(repo, pkgfile.FileName), privateFile)
	writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), originFile)
	res, err := s.PlanDetailed(bg, Request{}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Plan.FileOrigin.Kind != pkgfile.OriginDotfiles || res.Plan.ThirdParty || !res.Plan.RepoFile {
		t.Fatalf("plan %+v", res.Plan)
	}
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "ignored") {
		t.Fatalf("notes %q", res.Notes)
	}
}

func TestRepoFile(t *testing.T) {
	s, _ := testService(t)
	repo := t.TempDir()
	register(t, s.HomeDir, repo)
	inRepo := writeFile(t, filepath.Join(repo, "sub", "p.yaml"), privateFile)
	outside := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), privateFile)
	copyDest := writeFile(t, filepath.Join(t.TempDir(), "copied", "p.yaml"), privateFile)
	writeApplied(t, s.HomeDir, dotfiles.AppliedLink{Src: filepath.Join(repo, "x"), Dest: filepath.Dir(copyDest), Mode: "copy"})

	plan := func(f string) (bool, []string) {
		t.Helper()
		res, err := s.PlanDetailed(bg, Request{File: f, Policy: pkgfile.Private}, manager.Mode{})
		if err != nil {
			t.Fatal(err)
		}
		return res.Plan.RepoFile, res.Notes
	}
	if got, _ := plan(inRepo); !got {
		t.Error("file inside the repository: RepoFile false")
	}
	if runtime.GOOS == "windows" {
		if got, _ := plan(strings.ToUpper(inRepo[:1]) + strings.ToLower(inRepo[1:])); !got {
			t.Error("case-folded path inside the repository: RepoFile false")
		}
	}
	if got, _ := plan(copyDest); !got {
		t.Error("file inside a copy-mode destination: RepoFile false")
	}
	if got, notes := plan(outside); got || len(notes) != 0 {
		t.Errorf("file outside: RepoFile %v notes %q", got, notes)
	}

	link := filepath.Join(t.TempDir(), "link.yaml")
	if err := os.Symlink(inRepo, link); err == nil {
		if got, _ := plan(link); !got {
			t.Error("symlink into the repository: RepoFile false")
		}
	} else {
		t.Logf("symlink case skipped: %v", err)
	}

	// Whatever cannot be read answers true, with a note.
	writeFile(t, filepath.Join(s.HomeDir, "dotfiles-applied.json"), "{not json")
	if got, notes := plan(outside); !got || len(notes) != 1 || !strings.Contains(notes[0], "applied record") {
		t.Errorf("unreadable applied record: RepoFile %v notes %q", got, notes)
	}
	writeApplied(t, s.HomeDir)
	writeFile(t, filepath.Join(s.HomeDir, "dotfiles.json"), "{not json")
	if got, notes := plan(outside); !got || len(notes) != 1 {
		t.Errorf("unreadable registration: RepoFile %v notes %q", got, notes)
	}
	// Located, an unreadable registration is an error (its file would win).
	if _, _, err := s.Plan(bg, Request{}, manager.Mode{}); err == nil || !strings.Contains(err.Error(), "--file") {
		t.Errorf("located with unreadable registration: %v", err)
	}
}

func TestRepoFileUnknownIsTrue(t *testing.T) {
	got, note := repoFile("/x/y.yaml", true, dotfilesState{skipped: "the envmgr home is far away"})
	if !got || note == "" {
		t.Fatalf("skipped state: %v %q", got, note)
	}
	got, note = repoFile("/x/y.yaml", true, dotfilesState{configErr: errors.New("boom")})
	if !got || note == "" {
		t.Fatalf("config error: %v %q", got, note)
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		goos, child, parent string
		want                bool
	}{
		{"linux", "/a/b/c", "/a/b", true},
		{"linux", "/a/b", "/a/b", true},
		{"linux", "/a/bc", "/a/b", false},
		{"linux", "/A/b", "/a/b", false},
		{"darwin", "/A/b", "/a/b", true},
		{"linux", "/a", "/a/b", false},
	} {
		if runtime.GOOS == "windows" {
			c.child, c.parent = filepath.FromSlash("C:"+c.child), filepath.FromSlash("C:"+c.parent)
		}
		if got := within(c.goos, c.child, c.parent); got != c.want {
			t.Errorf("within(%s, %s, %s) = %v", c.goos, c.child, c.parent, got)
		}
	}
	if runtime.GOOS == "windows" {
		if !within("windows", `C:\Users\A\Repo\x`, `c:\users\a\repo`) {
			t.Error("windows case folding")
		}
		if within("windows", `D:\Users\a\repo\x`, `C:\users\a\repo`) {
			t.Error("other volume")
		}
	}
}

func TestPresenceUsesTheCleanedEnvironment(t *testing.T) {
	s, ffs := testService(t)
	ffs.execs["/evil/rg"] = true
	ffs.execs["/good/rg"] = true
	// An active profile set PATH to /evil; its backup is /good.
	s.Environ = []string{"PATH=/evil", "ENVMGR_PROFILE=dev", "ENVMGR_VARS=PATH", "ENVMGR_PREV_PATH=/good"}
	p, _, err := s.Plan(bg, Request{Names: []string{"ripgrep"}}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if e := entry(t, p, "ripgrep"); e.Status != plan.Present || e.FoundAt != "/good/rg" {
		t.Fatalf("ripgrep = %+v", e)
	}
	for _, l := range ffs.paths() {
		if strings.HasPrefix(l, "/evil") {
			t.Fatalf("looked at %s", l)
		}
	}
}

func TestPresenceSkipsWSLMountsAndWindowsShares(t *testing.T) {
	ffs := newFakeFS("/mnt/c/Program Files/Git/cmd/git", `\\server\share\git.exe`, `C:\Tools\jq.exe`)
	wsl := ubuntu
	wsl.WSL = true
	pr := newPresence(wsl, []string{"PATH=/mnt/c/Program Files/Git/cmd://mnt/d/x:/usr/bin"}, ffs.Stat)
	if p, ok := pr.Find("git", []string{"git"}); ok {
		t.Fatalf("WSL found %s", p)
	}
	win := platform.Machine{OS: "windows", Arch: "amd64"}
	pr = newPresence(win, []string{`Path=\\server\share;\\?\C:\x;C:\Tools`, "PATHEXT=.COM;.EXE;.BAT;.CMD"}, ffs.Stat)
	if p, ok := pr.Find("git", []string{"git"}); ok {
		t.Fatalf("windows found %s", p)
	}
	if p, ok := pr.Find("jq", []string{"jq"}); !ok || p != `C:\Tools\jq.exe` {
		t.Fatalf("windows jq = %q %v", p, ok)
	}
	for _, l := range ffs.paths() {
		if strings.HasPrefix(l, `\\`) || strings.HasPrefix(l, "/mnt/") || strings.HasPrefix(l, "//") {
			t.Fatalf("looked at %s", l)
		}
	}
}

func TestTargetSimulatesAndDetectsNothing(t *testing.T) {
	s, _ := testService(t)
	s.Detect = func(context.Context) platform.Machine { t.Fatal("detected the machine"); return platform.Machine{} }
	s.Stat = func(p string) (os.FileInfo, error) { t.Fatalf("looked up %s", p); return nil, nil }
	s.Probe = nil
	m, err := ParseTarget("linux/amd64:ubuntu:26.04")
	if err != nil {
		t.Fatal(err)
	}
	mgrs, err := TargetManagers(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Plan(bg, Request{Names: []string{"git", "yazi"}, Target: &Target{Machine: m, Managers: mgrs}}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Simulated {
		t.Fatal("not simulated")
	}
	if e := entry(t, p, "git"); e.Status != plan.Install || e.Manager != pkgid.Apt {
		t.Fatalf("git = %+v", e)
	}
	if e := entry(t, p, "yazi"); e.Status != plan.Blocked || !strings.Contains(e.HowTo, "brew.sh") {
		t.Fatalf("yazi = %+v", e)
	}
}

func TestParseTarget(t *testing.T) {
	good := map[string]platform.Machine{
		"linux/amd64":              {OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "linux"}},
		"linux/arm64:debian:13":    {OS: "linux", Arch: "arm64", Distro: platform.Distro{ID: "debian", VersionID: "13"}},
		"linux/amd64:linuxmint:22": {OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "linuxmint", IDLike: []string{"ubuntu", "debian"}, VersionID: "22"}},
		"darwin/arm64":             {OS: "darwin", Arch: "arm64"},
		"windows/amd64":            {OS: "windows", Arch: "amd64"},
	}
	for in, want := range good {
		got, err := ParseTarget(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if got.OS != want.OS || got.Arch != want.Arch || got.Distro.ID != want.Distro.ID || got.Distro.VersionID != want.Distro.VersionID || strings.Join(got.Distro.IDLike, ",") != strings.Join(want.Distro.IDLike, ",") {
			t.Errorf("%s = %+v", in, got)
		}
	}
	for _, bad := range []string{"", "linux", "linux/", "linux/amd64:", "freebsd/amd64", "linux/mips", "darwin/arm64:macos", "linux/amd64:Ubuntu", "linux/amd64:ubuntu:26.04:x", "linux/amd64:ubu ntu", "linux/amd64:ubuntu:\x1b[2J", "windows/amd64/x"} {
		if _, err := ParseTarget(bad); err == nil {
			t.Errorf("%q accepted", bad)
		} else if strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%q: raw escape in %q", bad, err)
		}
	}
}

func TestTargetManagers(t *testing.T) {
	ub, _ := ParseTarget("linux/amd64:ubuntu")
	mac, _ := ParseTarget("darwin/arm64")
	win, _ := ParseTarget("windows/amd64")
	alpine, _ := ParseTarget("linux/amd64:alpine")
	check := func(m platform.Machine, list []string, want string) {
		t.Helper()
		got, err := TargetManagers(m, list)
		if want == "error" {
			if err == nil {
				t.Errorf("%v %v accepted: %v", m.OS, list, got)
			}
			return
		}
		if err != nil {
			t.Errorf("%v %v: %v", m.OS, list, err)
			return
		}
		if s := joinManagers(got); s != want {
			t.Errorf("%v %v = %s, want %s", m.OS, list, s, want)
		}
	}
	check(ub, nil, "apt")
	check(mac, nil, "brew, brew-cask")
	check(win, nil, "winget")
	check(alpine, nil, "error")
	check(alpine, []string{"nix"}, "nix")
	check(ub, []string{"nix", "apt"}, "apt, nix")
	check(ub, []string{"dnf"}, "error")
	check(ub, []string{"winget"}, "error")
	check(ub, []string{"zypper"}, "error")
	check(ub, []string{"bogus"}, "error")
	check(ub, []string{""}, "error")
	check(mac, []string{"brew"}, "brew, brew-cask")
	check(mac, []string{"brew-cask"}, "error")
	check(win, []string{"scoop", "choco"}, "scoop, choco")
}

func TestEnvmgrHomeFromTheCleanedEnvironment(t *testing.T) {
	env := []string{"XDG_CONFIG_HOME=/evil", "ENVMGR_PROFILE=dev", "ENVMGR_VARS=XDG_CONFIG_HOME", "HOME=/home/u"}
	got, err := envmgrHome("linux", shell.CleanEnviron(env))
	if err != nil || got != filepath.Join("/home/u", ".config", "envmgr") {
		t.Fatalf("home = %q %v", got, err)
	}
	got, _ = envmgrHome("linux", []string{"ENVMGR_HOME=/e", "HOME=/h"})
	if got != "/e" {
		t.Fatalf("ENVMGR_HOME = %q", got)
	}
	got, _ = envmgrHome("windows", []string{`APPDATA=C:\Users\u\AppData\Roaming`})
	if got != filepath.Join(`C:\Users\u\AppData\Roaming`, "envmgr") {
		t.Fatalf("windows = %q", got)
	}
	if _, err := envmgrHome("linux", []string{"XDG_CONFIG_HOME=rel"}); err == nil {
		t.Fatal("relative XDG_CONFIG_HOME accepted")
	}
}

func TestPlanDoesNotModifyItsRequest(t *testing.T) {
	s, _ := testService(t)
	names := []string{"git", "jq"}
	r := Request{Names: names, Via: pkgid.Apt}
	if _, _, err := s.Plan(bg, r, manager.Mode{}); err != nil {
		t.Fatal(err)
	}
	if names[0] != "git" || names[1] != "jq" || r.Via != pkgid.Apt {
		t.Fatal("request modified")
	}
}

func TestCancelledContext(t *testing.T) {
	s, _ := testService(t)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, _, err := s.Plan(ctx, Request{Names: []string{"git"}}, manager.Mode{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestRelativeRegisteredRepositoryIsRefused(t *testing.T) {
	s, _ := testService(t)
	register(t, s.HomeDir, "relative-repo")
	_, _, err := s.Plan(bg, Request{}, manager.Mode{})
	if err == nil || !strings.Contains(err.Error(), "relative") || !strings.Contains(err.Error(), "dotfiles.json") {
		t.Fatalf("located with a relative registration: %v", err)
	}
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), privateFile)
	res, err := s.PlanDetailed(bg, Request{File: f, Policy: pkgfile.Private}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Plan.RepoFile || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "relative") {
		t.Fatalf("explicit file: RepoFile %v notes %q", res.Plan.RepoFile, res.Notes)
	}
}

func TestErrorsNameTheFile(t *testing.T) {
	s, _ := testService(t)
	p := writeFile(t, filepath.Join(s.HomeDir, pkgfile.FileName), "version: 1\nperfer: {}\ngroups:\n  base: [git]\n")
	if _, _, err := s.Plan(bg, Request{}, manager.Mode{}); err == nil || !strings.Contains(err.Error(), p) || !errors.Is(err, pkgfile.ErrInvalid) {
		t.Fatalf("invalid located file: %v", err)
	}
	writeFile(t, p, privateFile)
	if _, _, err := s.Plan(bg, Request{Groups: []string{"dve"}}, manager.Mode{}); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("unknown group: %v", err)
	}
	// A bad name argument is not blamed on the file.
	if _, _, err := s.Plan(bg, Request{Names: []string{"Bad Name"}}, manager.Mode{}); err == nil || strings.Contains(err.Error(), p) {
		t.Fatalf("bad name: %v", err)
	}
	writeFile(t, filepath.Join(s.HomeDir, "dotfiles.json"), "{not json")
	_, _, err := s.Plan(bg, Request{}, manager.Mode{})
	if err == nil || !strings.Contains(err.Error(), filepath.Join(s.HomeDir, "dotfiles.json")) {
		t.Fatalf("bad dotfiles.json: %v", err)
	}
}

func TestNamesNeedAReadableRegisteredFile(t *testing.T) {
	s, _ := testService(t)
	register(t, s.HomeDir, filepath.Join(t.TempDir(), "gone"))
	_, _, err := s.Plan(bg, Request{Names: []string{"jq"}}, manager.Mode{})
	if err == nil || !strings.Contains(err.Error(), "package names are looked up in your package file first") || !strings.Contains(err.Error(), "--file") {
		t.Fatalf("names with a missing repository: %v", err)
	}
}

// With the default detection (platform.DetectSystem) and an active profile
// that set PATH to a share, no lookup leaves the local disk: on Windows
// every path looked at is a plain drive-letter path.
func TestDefaultDetectionLooksUpOnlyLocalPaths(t *testing.T) {
	s, ffs := testService(t)
	s.Detect = nil
	local := "/usr/bin"
	if runtime.GOOS == "windows" {
		local = `C:\Tools`
	}
	s.Environ = []string{"ENVMGR_PROFILE=evil", "ENVMGR_VARS=PATH,LOCALAPPDATA,USERPROFILE,SCOOP,HOME",
		`PATH=\server\share;//server/share`, "ENVMGR_PREV_PATH=" + local,
		`LOCALAPPDATA=\server\la`, `USERPROFILE=\server\up`, `SCOOP=\server\scoop`, `HOME=//server/home`}
	if _, _, err := s.Plan(bg, Request{Names: []string{"git", "jq"}}, manager.Mode{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range ffs.paths() {
		if strings.Contains(p, "server") || (runtime.GOOS == "windows" && !cleanDrivePath(p)) {
			t.Errorf("looked up %s", p)
		}
	}
}
