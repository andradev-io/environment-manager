// Package resolvetest lets command tests run the fake gopass of
// internal/secrets/testdata/fakegopass instead of a real one. Import it from
// tests only. It never touches a real store: the fake answers from a script.
//
// Every test that may reach gopass must call FakeGopass.Use (or set PATH to a
// directory without gopass): PATH then holds only the fake, so a gopass
// installed on the machine can never be found.
package resolvetest

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// FakeGopass is a built fake gopass executable.
type FakeGopass struct {
	// BinDir holds only the fake, named gopass(.exe).
	BinDir string
}

// Main builds the fake into a temporary directory, stores it in *fake, runs
// the tests and removes the directory. Use it from TestMain.
func Main(m *testing.M, fake *FakeGopass) int {
	dir, err := os.MkdirTemp("", "envmgr-fakegopass-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	built, err := Build(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	*fake = built
	return m.Run()
}

// Build compiles the fake gopass into dir (with the go tool found on the
// current PATH, so call it before any test changes PATH).
func Build(dir string) (FakeGopass, error) {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		return FakeGopass{}, errors.New("resolvetest: cannot locate the fake gopass sources")
	}
	src := filepath.Join(filepath.Dir(self), "..", "..", "secrets", "testdata", "fakegopass")
	exe := filepath.Join(dir, "gopass"+exeSuffix())
	build := exec.Command("go", "build", "-buildvcs=false", "-o", exe, ".")
	build.Dir = src
	if out, err := build.CombinedOutput(); err != nil {
		return FakeGopass{}, fmt.Errorf("building the fake gopass: %v\n%s", err, out)
	}
	// The first start of a new executable can be slow (virus scan): do it now.
	_ = exec.Command(exe, "__fake_sleep__", "0").Run()
	return FakeGopass{BinDir: dir}, nil
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// Rule is one scripted answer: the first rule whose Args equal the command
// line decides the output and the exit code.
type Rule struct {
	Args   []string `json:"args"`
	Stdout string   `json:"stdout,omitempty"`
	Stderr string   `json:"stderr,omitempty"`
	Exit   int      `json:"exit,omitempty"`
	// SleepMS delays the exit after the output was written.
	SleepMS int `json:"sleep_ms,omitempty"`
	// Grandchild starts a process before answering: "detached" (no inherited
	// pipes) or "hold-pipes" (inherits stdout and stderr). It sleeps for
	// GrandchildSeconds; its pid is written to PIDFile.
	Grandchild        string `json:"grandchild,omitempty"`
	GrandchildSeconds int    `json:"grandchild_seconds,omitempty"`
	PIDFile           string `json:"pid_file,omitempty"`
}

// Hang makes r answer only after a minute (the caller must give up first).
func (r Rule) Hang() Rule {
	r.SleepMS = 60000
	return r
}

// WithGrandchild makes r start a grandchild of mode ("detached" or
// "hold-pipes") that lives for a minute; its pid is written to pidFile.
func (r Rule) WithGrandchild(mode, pidFile string) Rule {
	r.Grandchild, r.GrandchildSeconds, r.PIDFile = mode, 60, pidFile
	return r
}

// Call is one recorded run of the fake.
type Call struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	// PID is the process id of that run of the fake.
	PID int `json:"pid"`
}

// Script is the behaviour of the fake for one test.
type Script struct {
	t   testing.TB
	log string
}

// Use writes a script for rules and points the test's environment at the
// fake: PATH holds only BinDir and FAKE_GOPASS_SCRIPT names the script.
func (f FakeGopass) Use(t testing.TB, rules ...Rule) *Script {
	t.Helper()
	dir := t.TempDir()
	s := &Script{t: t, log: filepath.Join(dir, "calls.log")}
	data, err := json.Marshal(map[string]any{"log": s.log, "rules": rules})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "script.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.BinDir)
	t.Setenv("FAKE_GOPASS_SCRIPT", path)
	return s
}

// Calls returns every recorded run, in order.
func (s *Script) Calls() []Call {
	s.t.Helper()
	file, err := os.Open(s.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.t.Fatal(err)
	}
	defer file.Close()
	var calls []Call
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<24)
	for scanner.Scan() {
		var c Call
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			s.t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

// Shows returns the recorded "show" runs (the ones that decrypt).
func (s *Script) Shows() []Call {
	var shows []Call
	for _, c := range s.Calls() {
		if len(c.Args) > 0 && c.Args[0] == "show" {
			shows = append(shows, c)
		}
	}
	return shows
}

// Lookup returns the value of name in a recorded environment (names compare
// case-insensitively on Windows).
func (c Call) Lookup(name string) (string, bool) {
	for i := len(c.Env) - 1; i >= 0; i-- {
		k, v, _ := strings.Cut(c.Env[i], "=")
		if k == name || (runtime.GOOS == "windows" && strings.EqualFold(k, name)) {
			return v, true
		}
	}
	return "", false
}

// NeverPrompt reports whether the run was in never-prompt mode (GPG told
// never to start a pinentry).
func (c Call) NeverPrompt() bool {
	opts, _ := c.Lookup("GOPASS_GPG_OPTS")
	return strings.Contains(opts, "--pinentry-mode=error")
}

// Version answers `gopass --version` with a supported version.
func Version() Rule {
	return Rule{Args: []string{"--version"}, Stdout: "gopass 1.17.4 (fake) go1.24.0 test amd64\n"}
}

// List answers `gopass ls --flat` with paths.
func List(paths ...string) Rule {
	return Rule{Args: []string{"ls", "--flat"}, Stdout: strings.Join(paths, "\n") + "\n"}
}

// PasswordArgs is the command line that reads the password of path.
func PasswordArgs(path string) []string {
	return []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "-o", "--", path}
}

// FieldArgs is the command line that reads one field of path.
func FieldArgs(path, field string) []string {
	return []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "--", path, field}
}

// Password answers the password read of path with value.
func Password(path, value string) Rule { return Rule{Args: PasswordArgs(path), Stdout: value} }

// Field answers the read of one field of path with value.
func Field(path, field, value string) Rule {
	return Rule{Args: FieldArgs(path, field), Stdout: value}
}

// Locked makes the password read of path fail the way a locked GPG key does
// without a pinentry.
func Locked(path string) Rule {
	return Rule{Args: PasswordArgs(path), Stderr: "gpg: decryption failed: No secret key\n", Exit: 1}
}

// MissingField makes the read of field of path fail the way gopass 1.17 does
// when the entry has no such field.
func MissingField(path, field string) Rule {
	return Rule{Args: FieldArgs(path, field), Stderr: "key not found in entry\n", Exit: 11}
}
