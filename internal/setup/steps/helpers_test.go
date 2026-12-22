package steps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// fakeGopass stands in for gopass; it records how often it was asked.
type fakeGopass struct {
	mu       sync.Mutex
	info     secrets.StoreInfo
	err      error
	probes   int
	verifies int
}

func (g *fakeGopass) Probe(ctx context.Context, _ secrets.Options) (secrets.StoreInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.probes++
	return g.info, g.err
}

func (g *fakeGopass) Verify(ctx context.Context, refs []secrets.NamedRef, _ secrets.Options) ([]secrets.VerifyResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.verifies++
	return nil, errors.New("Verify must never be called by the setup steps")
}

func (g *fakeGopass) counts() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.probes, g.verifies
}

// fixture is a temp home, a temp ENVMGR_HOME, an isolated git configuration
// and fakes for every probe. Nothing outside root is written.
type fixture struct {
	t       *testing.T
	root    string
	home    string
	em      string
	env     setup.Env // copied for every run
	d       *deps
	gopass  *fakeGopass
	mu      sync.Mutex
	queries [][]string // argv of every sys.output call
	keys    map[string]error
	saved   []savedKey // keys given to the fake credential store
	saveErr error      // the fake credential store's answer to a save
	// hidden builds the hidden reader of attended runs on the run's Reader;
	// nil: none (a hidden question needs a person).
	hidden func(in *prompt.Reader) setup.SecretReader
}

var fixedNow = time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

func fakeExe() string {
	if runtime.GOOS == "windows" {
		return `C:\envmgr-test-bin\envmgr.exe`
	}
	return "/opt/envmgr-test-bin/envmgr"
}

// baseEnviron is this process's environment without the variables that
// would lead to the real home, git configuration or envmgr state.
func baseEnviron() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if u == "HOME" || u == "USERPROFILE" || u == "ZDOTDIR" || u == "HOMEDRIVE" || u == "HOMEPATH" || u == "APPDATA" ||
			strings.HasPrefix(u, "GIT_") || strings.HasPrefix(u, "XDG_") || strings.HasPrefix(u, "ENVMGR_") || strings.HasPrefix(u, "GOPASS") || u == "PASSWORD_STORE_DIR" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// Resolved, so paths envmgr resolves compare equal to the fixture's (a
	// runner's temp folder may be an 8.3 name, or behind a link on macOS).
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, home: filepath.Join(root, "home"), em: filepath.Join(root, "envmgr-home"), keys: map[string]error{}}
	for _, d := range []string{f.home, filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitcfg := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(gitcfg, []byte("[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A gopass that is set up: --plan does not ask one without a configuration.
	gopassConfig := filepath.Join(f.home, ".config", "gopass", "config")
	if err := os.MkdirAll(filepath.Dir(gopassConfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gopassConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	environ := append(baseEnviron(),
		"HOME="+f.home, "USERPROFILE="+f.home, "APPDATA="+filepath.Join(f.home, "AppData", "Roaming"),
		"GIT_CONFIG_GLOBAL="+gitcfg, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	f.gopass = &fakeGopass{err: secrets.ErrNotInstalled}
	f.env = setup.Env{
		Machine: platform.Machine{OS: runtime.GOOS, Arch: runtime.GOARCH, Shells: []platform.Shell{{Kind: shell.Bash, Path: "/bin/bash"}}},
		Home:    f.home,
		Store:   &profile.Store{Dir: f.em},
		HookEnv: hook.Env{GOOS: runtime.GOOS, Home: f.home, Documents: filepath.Join(f.home, "Documents"), Getenv: func(string) string { return "" }},
		Environ: environ,
		Secrets: secretcheck.Env{Gopass: f.gopass, Environ: environ},
		Inputs:  setup.Inputs{Answers: map[string]string{}},
	}
	canLink := canSymlink(t)
	f.d = &deps{
		o: Options{
			Hook:     hook.Params{Exe: fakeExe(), DefaultSelection: filepath.Join(root, "cfg", "envmgr", "selected.json")},
			RealHome: f.home,
			Now:      func() time.Time { return fixedNow },
		},
		sys: &system{
			lookPath: func(name string) (string, error) {
				if name == "git" {
					return exec.LookPath("git")
				}
				return "", exec.ErrNotFound
			},
			output: func(ctx context.Context, argv []string, environ []string) (string, error) {
				f.mu.Lock()
				f.queries = append(f.queries, append([]string(nil), argv...))
				f.mu.Unlock()
				if strings.Contains(strings.ToLower(filepath.Base(argv[0])), "powershell") {
					return "RemoteSigned\r\n", nil
				}
				return "git version 2.99.0\n", nil
			},
			symlinks:  func() (bool, error) { return canLink, nil },
			tempDir:   func() string { return filepath.Join(root, "tmp") },
			systemDir: func() string { return "" },
		},
		findKey: func(ctx context.Context, server, app, env string) (string, string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if err, ok := f.keys[app+"/"+env]; ok {
				if err != nil {
					return "", "", err
				}
				return "k", "the OS credential store", nil
			}
			return "", "", errors.New("unexpected key lookup")
		},
		// The fake credential store: a saved key is found as "k" afterwards.
		// It writes the login record as the real one does (SaveAPIKeyIn).
		saveKey: func(home, server, app, env, key string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.saved = append(f.saved, savedKey{server: server, target: app + "/" + env, key: key})
			if f.saveErr != nil {
				return f.saveErr
			}
			f.keys[app+"/"+env] = nil
			return profileops.RecordSavedKey(home, server, app, env)
		},
		setupCommand: secrets.SetupCommand,
		// No test starts a gopass by accident: the ones that do replace this.
		runSetup: func(cmd *exec.Cmd) error {
			t.Errorf("gopass was started: %v", cmd.Args)
			return errors.New("gopass must not run in this test")
		},
	}
	f.d.verify = f.d.verifyWithResolver
	return f
}

// savedKey is one call of the fake credential store.
type savedKey struct{ server, target, key string }

func (f *fixture) queryCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
}

// canSymlink reports whether this process may create symlinks (Windows
// without Developer Mode may not).
func canSymlink(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return os.Symlink(filepath.Join(dir, "t"), filepath.Join(dir, "l")) == nil
}

// linkMode is the mode this machine can link with.
func (f *fixture) linkModeHere() string {
	if canSymlink(f.t) {
		return LinkModeSymlink
	}
	return LinkModeCopy
}

func (f *fixture) step(id setup.ID) setup.Step {
	for _, s := range newSteps(f.d) {
		if s.ID() == id {
			return s
		}
	}
	f.t.Fatalf("no step %s", id)
	return nil
}

func (f *fixture) newEnv(answers map[string]string) *setup.Env {
	e := f.env
	e.Inputs = setup.Inputs{Answers: map[string]string{}}
	for k, v := range answers {
		e.Inputs.Answers[k] = v
	}
	return &e
}

func (f *fixture) write(rel, content string) string {
	f.t.Helper()
	p := filepath.Join(f.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// --- git ---------------------------------------------------------------

func (f *fixture) git(dir string, args ...string) {
	f.t.Helper()
	all := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)
	cmd := exec.Command("git", all...)
	cmd.Dir = dir
	cmd.Env = f.env.Environ
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

type link struct {
	Src  string   `json:"src"`
	Dest string   `json:"dest"`
	OS   []string `json:"os,omitempty"`
}

func manifestJSON(links ...link) string {
	b, _ := json.Marshal(map[string]any{"links": links})
	return string(b)
}

// repoFiles writes a dotfiles repository (files plus manifest) to dir.
func writeRepo(t *testing.T, dir string, files map[string]string, links ...link) {
	t.Helper()
	files[".dotfiles.config.json"] = manifestJSON(links...)
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

var defaultLinks = []link{{Src: "gitconfig", Dest: "~/.gitconfig"}, {Src: "vimrc", Dest: "~/.vimrc"}}

func defaultFiles() map[string]string {
	return map[string]string{"gitconfig": "[user]\n\tname = t\n", "vimrc": "set nocompatible\n"}
}

// bareRepo makes a local bare repository with a dotfiles manifest and returns
// its file:// URL.
func (f *fixture) bareRepo(links ...link) string {
	f.t.Helper()
	needGit(f.t)
	if len(links) == 0 {
		links = defaultLinks
	}
	work := filepath.Join(f.root, "src-work")
	writeRepo(f.t, work, defaultFiles(), links...)
	f.git(work, "init", "-q")
	f.git(work, "add", "-A")
	f.git(work, "commit", "-q", "-m", "init")
	bare := filepath.Join(f.root, "remote", "dotfiles.git")
	f.git(f.root, "clone", "-q", "--bare", work, bare)
	return fileURL(bare)
}

func fileURL(p string) string {
	u := filepath.ToSlash(p)
	if !strings.HasPrefix(u, "/") {
		u = "/" + u
	}
	return "file://" + u
}

// localRepo writes a dotfiles folder (no git) and returns it.
func (f *fixture) localRepo(name string, links ...link) string {
	f.t.Helper()
	if len(links) == 0 {
		links = defaultLinks
	}
	dir := filepath.Join(f.root, name)
	writeRepo(f.t, dir, defaultFiles(), links...)
	return dir
}

func (f *fixture) register(dir, source string) {
	f.t.Helper()
	b, _ := json.Marshal(map[string]string{"dir": dir, "source": source})
	if err := os.MkdirAll(f.em, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.em, "dotfiles.json"), b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// --- running -----------------------------------------------------------

type runResult struct {
	rep            *setup.Report
	code           int
	stdout, stderr string
}

func (r runResult) entry(t *testing.T, id setup.ID) setup.Entry {
	t.Helper()
	for _, e := range r.rep.Entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no entry %s in the report", id)
	return setup.Entry{}
}

func (r runResult) outcome(t *testing.T, id setup.ID, want setup.Outcome) {
	t.Helper()
	if e := r.entry(t, id); e.Outcome != want {
		t.Errorf("%s: outcome %s (%s), want %s\nstderr:\n%s\nstdout:\n%s", id, e.Outcome, e.Reason, want, r.stderr, r.stdout)
	}
}

type runMode int

const (
	attendedRun runMode = iota
	yesRun
	planRun    // --plan
	planYesRun // --plan --yes
)

// run goes through the real setup.Run with every step of this phase. For an
// attended run stdin is a pipe holding input (then closed: a question past
// it reads end of input).
func (f *fixture) run(mode runMode, answers map[string]string, input string) runResult {
	f.t.Helper()
	return f.runOnly(mode, answers, input)
}

// runOnly is run with only the steps named (all when none is).
func (f *fixture) runOnly(mode runMode, answers map[string]string, input string, only ...setup.ID) runResult {
	f.t.Helper()
	env := f.newEnv(answers)
	env.Unattended = mode == yesRun || mode == planYesRun
	env.PlanOnly = mode == planRun || mode == planYesRun
	reg, err := setup.NewRegistry(newSteps(f.d)...)
	if err != nil {
		f.t.Fatal(err)
	}
	selected := reg.Steps()
	if len(only) > 0 {
		if selected, err = reg.Select(only, nil); err != nil {
			f.t.Fatal(err)
		}
		env.Explicit = map[setup.ID]bool{}
		for _, id := range only {
			env.Explicit[id] = true
		}
	}
	var stdout, stderr safeBuffer
	opts := setup.Options{Steps: selected, Env: env, Out: &stdout, Err: &stderr, Signals: make(chan os.Signal), Exit: func(int) {}}
	if mode == attendedRun {
		r, w, err := os.Pipe()
		if err != nil {
			f.t.Fatal(err)
		}
		defer r.Close()
		if _, err := w.WriteString(input); err != nil {
			f.t.Fatal(err)
		}
		w.Close()
		opts.In, opts.Terminal = r, true
		if f.hidden != nil {
			// One Reader for the questions and the hidden answers, as the
			// command wires them.
			opts.Input = prompt.NewReader(r)
			opts.Secret = f.hidden(opts.Input)
		}
	}
	rep, err := setup.Run(context.Background(), opts)
	code := exitcode.Code(err)
	if code == exitcode.Refused {
		f.t.Fatalf("refused: %v", err)
	}
	return runResult{rep: rep, code: code, stdout: stdout.String(), stderr: stderr.String()}
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// snapshot lists every path under the dirs with mode, size, modification
// time, link target and content hash.
func snapshot(t *testing.T, dirs ...string) string {
	t.Helper()
	var lines []string
	for _, dir := range dirs {
		filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) || p != dir {
					lines = append(lines, "ERR "+p+" "+err.Error())
				}
				return nil
			}
			line := fmt.Sprintf("%s %s %d %d", p, info.Mode(), info.Size(), info.ModTime().UnixNano())
			if info.Mode()&os.ModeSymlink != 0 {
				target, _ := os.Readlink(p)
				line += " -> " + target
			} else if info.Mode().IsRegular() {
				b, _ := os.ReadFile(p)
				sum := sha256.Sum256(b)
				line += " " + hex.EncodeToString(sum[:8])
			}
			lines = append(lines, line)
			return nil
		})
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// scripted is an Asker with fixed answers per question id; any other question
// fails the test.
type scripted struct {
	t        *testing.T
	confirm  map[string]bool
	choose   map[string]string
	many     map[string][]string
	input    map[string]string
	secret   map[string]string
	asked    []string
	unknownQ error
	menus    map[string][]setup.Choice // the entries of each menu asked, by question id
}

func (s *scripted) note(q setup.Question) { s.asked = append(s.asked, q.ID) }

func (s *scripted) Confirm(ctx context.Context, q setup.Question) (bool, error) {
	s.note(q)
	if v, ok := s.confirm[q.ID]; ok {
		return v, nil
	}
	s.t.Errorf("unexpected confirmation %q (%s)", q.ID, q.Text)
	return false, setup.ErrQuit
}

func (s *scripted) Choose(ctx context.Context, q setup.Question, c []setup.Choice) (string, error) {
	s.note(q)
	if s.menus == nil {
		s.menus = map[string][]setup.Choice{}
	}
	s.menus[q.ID] = c
	if v, ok := s.choose[q.ID]; ok {
		// "label:<text>" picks the entry whose label contains text, whatever
		// its key (menu keys are numbered by what is offered).
		if want, isLabel := strings.CutPrefix(v, "label:"); isLabel {
			for _, ch := range c {
				if strings.Contains(ch.Label, want) {
					return ch.Key, nil
				}
			}
			s.t.Errorf("menu %q has no entry %q: %+v", q.ID, want, c)
			return "", setup.ErrQuit
		}
		return v, nil
	}
	s.t.Errorf("unexpected menu %q (%s)", q.ID, q.Text)
	return "", setup.ErrQuit
}

func (s *scripted) ChooseMany(ctx context.Context, q setup.Question, c []setup.Choice) ([]string, error) {
	s.note(q)
	if v, ok := s.many[q.ID]; ok {
		return v, nil
	}
	s.t.Errorf("unexpected menu %q (%s)", q.ID, q.Text)
	return nil, setup.ErrQuit
}

func (s *scripted) Input(ctx context.Context, q setup.Question, def string, valid func(string) error) (string, error) {
	s.note(q)
	v, ok := s.input[q.ID]
	if !ok {
		s.t.Errorf("unexpected input %q (%s)", q.ID, q.Text)
		return "", setup.ErrQuit
	}
	if v == "" {
		v = def
	}
	if valid != nil {
		if err := valid(v); err != nil {
			return "", fmt.Errorf("invalid answer: %w", err)
		}
	}
	return v, nil
}

func (s *scripted) Secret(ctx context.Context, q setup.Question) (string, error) {
	s.note(q)
	if v, ok := s.secret[q.ID]; ok {
		return v, nil
	}
	s.t.Errorf("unexpected secret question %q", q.ID)
	return "", setup.ErrQuit
}

// detect runs Detect of one step.
func (f *fixture) detect(id setup.ID, env *setup.Env) setup.Status {
	f.t.Helper()
	st, err := f.step(id).Detect(context.Background(), env)
	if err != nil {
		f.t.Fatalf("%s Detect: %v", id, err)
	}
	return st
}

func wantState(t *testing.T, st setup.Status, want setup.State) {
	t.Helper()
	if st.State != want {
		t.Errorf("state %s (%s), want %s; findings %+v", st.State, st.Summary, want, st.Findings)
	}
}

// runOp runs an operation unattended (or attended), output captured.
func runOp(t *testing.T, op setup.Operation, unattended bool) (setup.Result, string) {
	t.Helper()
	var b safeBuffer
	res := op.Run(context.Background(), setup.IO{Out: &b, Err: &b, Unattended: unattended, Hold: func(string) func() { return func() {} }})
	return res, b.String()
}
