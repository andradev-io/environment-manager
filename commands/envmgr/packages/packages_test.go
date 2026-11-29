package packages

import (
	"bytes"
	gocontext "context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/spf13/cobra"
)

type fakeInfo struct{ mode fs.FileMode }

func (i fakeInfo) Name() string       { return "x" }
func (i fakeInfo) Size() int64        { return 1 }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return false }
func (i fakeInfo) Sys() any           { return nil }

// fakeFS: a Linux machine with apt and git; nothing else exists.
type fakeFS map[string]bool

func (f fakeFS) Stat(p string) (fs.FileInfo, error) {
	if f[p] {
		return fakeInfo{0o755}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}
func (f fakeFS) ReadDir(p string) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: p, Err: fs.ErrNotExist}
}
func (f fakeFS) ReadFile(p string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: p, Err: fs.ErrNotExist}
}

var ubuntu = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}}

// world is a test machine: a temporary envmgr home and the fake Ubuntu.
type world struct {
	t        *testing.T
	home     string
	terminal bool
	answer   func() (bool, error)
	asked    int
	// discardErr is what the discard step returns; discards counts calls
	// and sawReview whether the review was on stderr by then.
	discardErr error
	discards   int
	sawReview  bool
}

func newWorld(t *testing.T) *world {
	return &world{t: t, home: t.TempDir(), terminal: true, answer: func() (bool, error) { return false, nil }}
}

func (w *world) deps() deps {
	ffs := fakeFS{"/usr/bin/apt-get": true, "/usr/bin/git": true}
	return deps{
		service: func() (*ipkg.Service, error) {
			return &ipkg.Service{
				HomeDir: w.home,
				Environ: []string{"PATH=/usr/bin:/bin", "HOME=/home/u"},
				Detect:  func(gocontext.Context) platform.Machine { return ubuntu },
				Probe:   ffs,
				Stat:    ffs.Stat,
			}, nil
		},
		terminal: func() bool { return w.terminal },
		discard: func(out io.Writer) error {
			w.discards++
			if b, ok := out.(*bytes.Buffer); ok {
				w.sawReview = strings.Contains(b.String(), "removes its origin line")
			}
			return w.discardErr
		},
		confirm: func(_ gocontext.Context, out io.Writer, q string) (bool, error) {
			if w.discards == 0 {
				w.t.Error("asked before discarding typed-ahead input")
			}
			w.asked++
			io.WriteString(out, "  "+q+" [y/N] ")
			return w.answer()
		},
	}
}

type result struct {
	code           int
	stdout, stderr string
	err            error
}

func (w *world) run(args ...string) result {
	w.t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true, SilenceUsage: true}
	newCommand(nil, root, w.deps())
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return result{code: exitcode.Code(err), stdout: out.String(), stderr: errb.String(), err: err}
}

func (r result) msg() string {
	if r.err == nil {
		return ""
	}
	return r.err.Error()
}

func writeFile(t *testing.T, p, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const homeFile = `version: 1
groups:
  base: [git, ripgrep]
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
`

func TestPlanNoFile(t *testing.T) {
	w := newWorld(t)
	r := w.run("packages", "plan")
	if r.code != 1 || !strings.Contains(r.msg(), "no package file") || !strings.Contains(r.msg(), pkgfile.StarterExample) {
		t.Fatalf("code %d msg %q", r.code, r.msg())
	}
	if r.stdout != "" {
		t.Fatalf("stdout %q", r.stdout)
	}
}

func TestPlanText(t *testing.T) {
	w := newWorld(t)
	p := writeFile(t, filepath.Join(w.home, pkgfile.FileName), homeFile)
	r := w.run("packages", "plan")
	if r.code != 0 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	for _, want := range []string{"Package file: " + p, "Machine: linux/amd64, ubuntu 26.04 (like debian)", "Managers: apt",
		"git      present  found at /usr/bin/git", "ripgrep  install  apt", "sudo /usr/bin/apt-get install --no-remove -y -- ripgrep",
		"apt (from your file)", "Nothing was run.", "Present means a binary was found"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("no %q in\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "Setup:") {
		t.Errorf("own file shown as someone else's:\n%s", r.stdout)
	}
	r = w.run("packages", "plan", "--group", "work")
	if r.code != 0 || strings.Contains(r.stdout, "ripgrep") || !strings.Contains(r.stdout, "my-tool") {
		t.Fatalf("--group work: %d\n%s", r.code, r.stdout)
	}
}

func TestPlanSomeoneElsesFile(t *testing.T) {
	w := newWorld(t)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 7}\ngroups:\n  base: [git]\n")
	r := w.run("packages", "plan")
	if r.code != 0 || !strings.Contains(r.stdout, "Setup: hub:ana/work (not reviewed by envmgr)") {
		t.Fatalf("code %d\n%s", r.code, r.stdout)
	}
}

func TestPlanNamesAndUnknown(t *testing.T) {
	w := newWorld(t)
	r := w.run("packages", "plan", "jq", "ripgrp")
	if r.code != 1 || !strings.Contains(r.msg(), `unknown package "ripgrp"`) {
		t.Fatalf("code %d msg %q", r.code, r.msg())
	}
	if !strings.Contains(r.stdout, `did you mean "ripgrep"?`) || !strings.Contains(r.stdout, "jq") {
		t.Fatalf("stdout\n%s", r.stdout)
	}
	r = w.run("packages", "plan", "jq")
	if r.code != 0 || strings.Contains(r.stdout, "Package file:") {
		t.Fatalf("names only: %d\n%s", r.code, r.stdout)
	}
	r = w.run("packages", "plan", "Not A Name")
	if r.code != 1 || !strings.Contains(r.msg(), "invalid package name") {
		t.Fatalf("invalid name: %d %q", r.code, r.msg())
	}
}

func TestPlanUnknownGroup(t *testing.T) {
	w := newWorld(t)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), homeFile)
	r := w.run("packages", "plan", "--group", "dve")
	if r.code != 1 || !strings.Contains(r.msg(), `"base", "work"`) {
		t.Fatalf("code %d msg %q", r.code, r.msg())
	}
}

func TestPlanInvalidFile(t *testing.T) {
	w := newWorld(t)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), "version: 1\nperfer: {}\ngroups:\n  base: [git]\n")
	r := w.run("packages", "plan")
	if r.code != 1 || !strings.Contains(r.msg(), "prefer") {
		t.Fatalf("code %d msg %q", r.code, r.msg())
	}
}

func TestPlanJSON(t *testing.T) {
	w := newWorld(t)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), homeFile)
	r := w.run("packages", "plan", "--json")
	if r.code != 0 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	var doc struct {
		PlanVersion int    `json:"planVersion"`
		ID          string `json:"id"`
		ThirdParty  bool   `json:"thirdParty"`
		Entries     []struct {
			Name, Status string
			Action       *struct{ Kind string } `json:"action"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, r.stdout)
	}
	if doc.PlanVersion != 1 || doc.ID == "" || doc.ThirdParty || len(doc.Entries) != 3 {
		t.Fatalf("doc %+v", doc)
	}
}

func TestPlanTarget(t *testing.T) {
	w := newWorld(t)
	r := w.run("packages", "plan", "--target", "windows/amd64", "--managers", "winget,scoop", "git", "ripgrep")
	if r.code != 0 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	for _, want := range []string{"SIMULATED windows/amd64", "winget.exe install --id Git.Git", "Not usable: choco (not on the simulated machine)"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("no %q in\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "present") {
		t.Errorf("simulated plan has present entries:\n%s", r.stdout)
	}
}

func TestPlanRefusedFlags(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{
		{"--target", "freebsd/amd64"},
		{"--target", "linux/amd64:\x1b[2J"},
		{"--target", ""},
		{"--target", "linux/amd64:ubuntu", "--managers", "dnf"},
		{"--target", "linux/amd64:ubuntu", "--managers", ""},
		{"--managers", "apt"},
		{"--file", ""},
		{"--group", ""},
		{"--catalog", " "},
		{"--bogus"},
		{"--json=maybe"},
	} {
		r := w.run(append([]string{"packages", "plan"}, args...)...)
		if r.code != 2 {
			t.Errorf("%q: code %d %q", args, r.code, r.msg())
		}
		if strings.ContainsRune(r.msg(), 0x1b) {
			t.Errorf("%q: raw escape in %q", args, r.msg())
		}
	}
	if r := w.run("packages", "bogus"); r.code != 2 {
		t.Errorf("unknown subcommand: %d %q", r.code, r.msg())
	}
}

func TestErrorsAreSafeForATerminal(t *testing.T) {
	w := newWorld(t)
	r := w.run("packages", "plan", "--file", filepath.Join(t.TempDir(), "x\x1b[2J\u202e.yaml"))
	if r.code != 1 || strings.ContainsRune(r.msg(), 0x1b) || strings.ContainsRune(r.msg(), 0x202e) {
		t.Fatalf("code %d msg %q", r.code, r.msg())
	}
	r = w.run("packages", "check", "--catalog", "\x1b]0;x\x07.json")
	if r.code != 1 || strings.ContainsRune(r.msg(), 0x1b) || strings.ContainsRune(r.msg(), 0x07) {
		t.Fatalf("catalog: code %d msg %q", r.code, r.msg())
	}
}

func TestPlanNotesInHeader(t *testing.T) {
	w := newWorld(t)
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: w.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, pkgfile.FileName), homeFile)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), homeFile)
	r := w.run("packages", "plan")
	if r.code != 0 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	head, _, _ := strings.Cut(r.stdout, "\n\n")
	if !strings.Contains(head, "Note: ignored "+filepath.Join(w.home, pkgfile.FileName)) || !strings.Contains(head, "(dotfiles repository)") {
		t.Fatalf("header\n%s", head)
	}
	r = w.run("packages", "plan", "--json")
	if r.code != 0 || !strings.Contains(r.stderr, "note: ignored") {
		t.Fatalf("json notes: %d %q", r.code, r.stderr)
	}
}

// snapshot is every file under dirs with its content hash and mode.
func snapshot(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, d := range dirs {
		err := filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := e.Info()
			if err != nil {
				return err
			}
			v := fi.Mode().String() + " " + fi.ModTime().String()
			if fi.Mode().IsRegular() {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				sum := sha256.Sum256(b)
				v += " " + hex.EncodeToString(sum[:])
			}
			out[p] = v
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// D4: plan, search and check write nothing (in the envmgr home and the
// dotfiles repository). That they start no process: the import test of
// internal/packages (no os/exec, no syscall exec in this package's files),
// and boundary_test.go (no file here but packages.go reaches the install
// command, and the reporting commands never call the engine's runner).
func TestReadOnlyCommandsWriteNothing(t *testing.T) {
	w := newWorld(t)
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: w.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, pkgfile.FileName), homeFile)
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), "version: 1\norigin: {ref: \"hub:x/y\"}\ngroups:\n  a: [git]\n")
	before := snapshot(t, w.home, repo)
	for _, args := range [][]string{
		{"packages", "plan"}, {"packages", "plan", "--json"}, {"packages", "plan", "git", "jq"},
		{"packages", "plan", "--target", "darwin/arm64"}, {"packages", "check"}, {"packages", "check", "--public"},
		{"packages", "search", "rip"}, {"packages", "plan", "--file", filepath.Join(w.home, pkgfile.FileName)},
	} {
		w.run(args...)
	}
	w.terminal = false
	w.run("packages", "adopt")
	after := snapshot(t, w.home, repo)
	if len(before) != len(after) {
		t.Fatalf("files before %d, after %d", len(before), len(after))
	}
	for p, v := range before {
		if after[p] != v {
			t.Errorf("%s changed: %s -> %s", p, v, after[p])
		}
	}
}

func TestCheckCommand(t *testing.T) {
	w := newWorld(t)
	if r := w.run("packages", "check"); r.code != 1 || !strings.Contains(r.msg(), "no package file") {
		t.Fatalf("no file: %d %q", r.code, r.msg())
	}
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), homeFile)
	r := w.run("packages", "check")
	if r.code != 0 || !strings.Contains(r.stdout, "OK.") || !strings.Contains(r.stdout, "2 groups, 3 items") {
		t.Fatalf("check: %d %q\n%s", r.code, r.msg(), r.stdout)
	}
	r = w.run("packages", "check", "--public")
	if r.code != 1 || !strings.Contains(r.stdout, "Problems:") || !strings.Contains(r.stdout, `"my-tool"`) {
		t.Fatalf("public: %d\n%s", r.code, r.stdout)
	}
	pub := writeFile(t, filepath.Join(t.TempDir(), "pub.yaml"), "version: 1\norigin: {ref: \"hub:a/b\"}\n# note\ngroups:\n  base: [git]\n")
	r = w.run("packages", "check", "--public", "--file", pub)
	if r.code != 1 || !strings.Contains(r.stdout, "origin") || !strings.Contains(r.stdout, "comment") {
		t.Fatalf("public with origin and comment: %d\n%s", r.code, r.stdout)
	}
	if r := w.run("packages", "check", "extra"); r.code != 2 {
		t.Fatalf("argument: %d", r.code)
	}
}

func TestSearchCommand(t *testing.T) {
	w := newWorld(t)
	r := w.run("packages", "search", "rip")
	if r.code != 0 || !strings.Contains(r.stdout, "ripgrep") || !strings.Contains(r.stdout, "[apt,") {
		t.Fatalf("search: %d\n%s", r.code, r.stdout)
	}
	r = w.run("packages", "search", "zzzz-nothing")
	if r.code != 0 || !strings.Contains(r.stdout, "No package") {
		t.Fatalf("no match: %d\n%s", r.code, r.stdout)
	}
	if r := w.run("packages", "search"); r.code != 2 {
		t.Fatalf("no text: %d", r.code)
	}
	if r := w.run("packages", "search", strings.Repeat("a", 201)); r.code != 2 {
		t.Fatalf("long text: %d", r.code)
	}
}

func listDir(t *testing.T, dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func TestPlanMentionsNoFutureFlags(t *testing.T) {
	w := newWorld(t)
	for _, target := range []string{"linux/amd64:fedora:43", "linux/amd64:arch", "windows/amd64"} {
		args := []string{"packages", "plan", "--target", target, "git", "ripgrep"}
		if target == "windows/amd64" {
			args = append(args, "--managers", "choco")
		}
		r := w.run(args...)
		if r.code != 0 || strings.Contains(r.stdout, "--accept") {
			t.Errorf("%s: %d\n%s", target, r.code, r.stdout)
		}
	}
	r := w.run("packages", "plan", "nosuch")
	if strings.Contains(r.stdout+r.msg(), "your file") || strings.Contains(r.msg(), "package file") {
		t.Errorf("no file, yet the file is named:\n%s\n%s", r.stdout, r.msg())
	}
}

func TestCheckPublicWordsForAPublisher(t *testing.T) {
	w := newWorld(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), "version: 1\norigin: {ref: \"hub:a/b\"}\ngroups:\n  base: [git]\n  work:\n    - my-tool: {apt: my-tool-pkg}\n")
	r := w.run("packages", "check", "--public", "--file", f)
	if r.code != 1 || strings.Contains(r.stdout, "adopt") || strings.Contains(r.stdout, "someone else's setup (") || !strings.Contains(r.stdout, "gives its own apt id") {
		t.Fatalf("%d\n%s", r.code, r.stdout)
	}
}
