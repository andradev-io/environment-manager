package secretcheck

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/secrets"
)

// These tests run the real *secrets.Gopass against the fake gopass of
// internal/secrets (testdata/fakegopass), so the states are proven end to end.

var fakeBinDir string

func TestMain(m *testing.M) {
	os.Exit(runWithFake(m))
}

func runWithFake(m *testing.M) int {
	dir, err := os.MkdirTemp("", "envmgr-secretcheck-fake-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	fakeBinDir = dir
	exe := filepath.Join(dir, "gopass"+exeSuffix())
	out, err := exec.Command("go", "build", "-buildvcs=false", "-o", exe, "../secrets/testdata/fakegopass").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "building the fake gopass: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

type fakeRule struct {
	Args   []string `json:"args"`
	Stdout string   `json:"stdout,omitempty"`
	Stderr string   `json:"stderr,omitempty"`
	Exit   int      `json:"exit,omitempty"`
}

type binaryFake struct {
	t   *testing.T
	env []string
	log string
}

func newBinaryFake(t *testing.T, rules ...fakeRule) *binaryFake {
	t.Helper()
	dir := t.TempDir()
	f := &binaryFake{t: t, log: filepath.Join(dir, "calls.log")}
	script := filepath.Join(dir, "script.json")
	data, err := json.Marshal(map[string]any{"log": f.log, "rules": rules})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.env = []string{"PATH=" + fakeBinDir, "FAKE_GOPASS_SCRIPT=" + script}
	if runtime.GOOS == "windows" {
		f.env = append(f.env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	return f
}

func (f *binaryFake) calls() [][]string {
	f.t.Helper()
	file, err := os.Open(f.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	defer file.Close()
	var calls [][]string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<24)
	for scanner.Scan() {
		var c struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			f.t.Fatal(err)
		}
		calls = append(calls, c.Args)
	}
	return calls
}

const goodVersion = "gopass 1.17.4 (fake) go1.24.0 test amd64\n"

func versionRule(stdout string) fakeRule {
	return fakeRule{Args: []string{"--version"}, Stdout: stdout}
}

func listRule(paths ...string) fakeRule {
	return fakeRule{Args: []string{"ls", "--flat"}, Stdout: strings.Join(paths, "\n") + "\n"}
}

func showArgs(path string) []string {
	return []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "-o", "--", path}
}

func TestStatusWithTheRealProvider(t *testing.T) {
	cases := []struct {
		name    string
		rules   []fakeRule
		noFake  bool
		want    State
		version string
	}{
		{"ready", []fakeRule{versionRule(goodVersion), listRule("a", "b")}, false, Ready, "1.17.4"},
		{"unrelated gopass", []fakeRule{versionRule("gopass - GTK+ password manager\n")}, false, UnknownVersion, ""},
		{"too old", []fakeRule{versionRule("gopass 1.15.0 (x)\n")}, false, TooOld, "1.15.0"},
		{"no store", []fakeRule{versionRule(goodVersion), {Args: []string{"ls", "--flat"}, Exit: 6}}, false, NoStore, "1.17.4"},
		{"listing failed", []fakeRule{versionRule(goodVersion), {Args: []string{"ls", "--flat"}, Exit: 1, Stderr: "boom"}}, false, Failed, "1.17.4"},
		{"not installed", nil, true, NotInstalled, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newBinaryFake(t, tc.rules...)
			env := f.env
			if tc.noFake {
				env = []string{"PATH=" + t.TempDir()}
			}
			s := Status(context.Background(), Env{Environ: env})
			if s.State != tc.want || s.Version != tc.version {
				t.Fatalf("Status = %+v (hint %q), want %v version %q", s, Hint(s), tc.want, tc.version)
			}
			if tc.want == Ready && (s.Secrets != 2 || s.Executable != filepath.Join(fakeBinDir, "gopass"+exeSuffix())) {
				t.Fatalf("Status = %+v", s)
			}
		})
	}
}

func TestCheckWithTheRealProvider(t *testing.T) {
	store := newStore(t)
	f := newBinaryFake(t, versionRule(goodVersion), listRule("work/api/dev", "work/db"),
		fakeRule{Args: showArgs("work/api/dev"), Stdout: "FAKE-VALUE-1"},
		fakeRule{Args: []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "--", "work/db", "user"}, Exit: 1, Stderr: "decryption failed: FAKE-VALUE-2\n"},
	)
	env := Env{Environ: f.env}

	// Even with the fake on the process PATH, References runs nothing.
	for _, entry := range f.env {
		name, value, _ := strings.Cut(entry, "=")
		t.Setenv(name, value)
	}
	if _, _, err := References(store); err != nil {
		t.Fatal(err)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("References ran gopass: %q", calls)
	}

	if _, err := Check(context.Background(), env, store, CheckOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls() {
		if c[0] == "show" {
			t.Fatalf("Check without Decrypt ran %q", c)
		}
	}
	if got := len(f.calls()); got != 2 {
		t.Fatalf("Check ran %d commands, want one version check and one listing", got)
	}

	report, err := Check(context.Background(), env, store, CheckOptions{Decrypt: true})
	if err != nil {
		t.Fatal(err)
	}
	byVar := map[string]Reference{}
	for _, r := range report.References {
		byVar[r.Var] = r
		if r.Err != nil && strings.Contains(r.Err.Error(), "FAKE-VALUE") {
			t.Fatalf("%s error holds a value: %v", r.Var, r.Err)
		}
	}
	if byVar["API_KEY"].Decrypt != Readable || byVar["DB_USER"].Decrypt != Unreadable || byVar["TOKEN"].Listing != Missing {
		t.Fatalf("references = %+v", report.References)
	}
	if !errors.Is(byVar["DB_USER"].Err, secrets.ErrDecrypt) || !secrets.PromptMayHelp(byVar["DB_USER"].Err) {
		t.Fatalf("DB_USER error = %v", byVar["DB_USER"].Err)
	}
	if !strings.HasPrefix(byVar["DB_USER"].Err.Error(), "DB_USER (gopass work/db field user)") {
		t.Fatalf("DB_USER error %q does not name the variable", byVar["DB_USER"].Err)
	}
	shows := 0
	for _, c := range f.calls() {
		if c[0] == "show" {
			shows++
			if slices.Contains(c, "work/tok") {
				t.Fatal("the missing reference was read")
			}
		}
	}
	if shows != 2 {
		t.Fatalf("%d reads, want 2", shows)
	}
}
