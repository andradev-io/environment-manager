package secrets

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// fakeBinDir holds the fake gopass built from testdata/fakegopass.
var fakeBinDir string

func TestMain(m *testing.M) {
	os.Exit(runWithFake(m))
}

func runWithFake(m *testing.M) int {
	dir, err := os.MkdirTemp("", "envmgr-fakegopass-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	fakeBinDir = dir
	exe := filepath.Join(dir, "gopass"+exeSuffix())
	out, err := exec.Command("go", "build", "-buildvcs=false", "-o", exe, "./testdata/fakegopass").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "building the fake gopass: %v\n%s", err, out)
		return 1
	}
	// The first start of a new executable can be slow (virus scan); keep that
	// out of the timing tests.
	_ = exec.Command(exe, "__fake_sleep__", "0").Run()
	return m.Run()
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

type fakeRule struct {
	Args              []string `json:"args"`
	Stdout            string   `json:"stdout,omitempty"`
	Stderr            string   `json:"stderr,omitempty"`
	Exit              int      `json:"exit,omitempty"`
	SleepMS           int      `json:"sleep_ms,omitempty"`
	Grandchild        string   `json:"grandchild,omitempty"`
	GrandchildSeconds int      `json:"grandchild_seconds,omitempty"`
	PIDFile           string   `json:"pid_file,omitempty"`
}

type fakeCall struct {
	Args  []string `json:"args"`
	Env   []string `json:"env"`
	Stdin string   `json:"stdin"`
	PID   int      `json:"pid"`
	PGRP  int      `json:"pgrp"`
}

type fake struct {
	t      *testing.T
	dir    string
	script string
	log    string
}

func newFake(t *testing.T, rules ...fakeRule) *fake {
	t.Helper()
	dir := t.TempDir()
	f := &fake{t: t, dir: dir, script: filepath.Join(dir, "script.json"), log: filepath.Join(dir, "calls.log")}
	data, err := json.Marshal(map[string]any{"log": f.log, "rules": rules})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.script, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// env is a minimal complete environment with the fake first on PATH.
func (f *fake) env(extra ...string) []string {
	env := []string{"PATH=" + fakeBinDir, "FAKE_GOPASS_SCRIPT=" + f.script}
	if runtime.GOOS == "windows" {
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	return append(env, extra...)
}

func (f *fake) calls() []fakeCall {
	f.t.Helper()
	file, err := os.Open(f.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	defer file.Close()
	var calls []fakeCall
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<24)
	for scanner.Scan() {
		var c fakeCall
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			f.t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

func (f *fake) pidFile(name string) string { return filepath.Join(f.dir, name+".pid") }

const goodVersion = "gopass 1.17.4 (fake) go1.24.0 test amd64\n"

func versionRule(stdout string) fakeRule {
	return fakeRule{Args: []string{"--version"}, Stdout: stdout}
}

func listRule(paths ...string) fakeRule {
	return fakeRule{Args: []string{"ls", "--flat"}, Stdout: strings.Join(paths, "\n") + "\n"}
}

func passwordArgs(path string) []string {
	return []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "-o", "--", path}
}

func fieldArgs(path, field string) []string {
	return []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "--", path, field}
}

func passwordRule(path, stdout string) fakeRule {
	return fakeRule{Args: passwordArgs(path), Stdout: stdout}
}

func fieldRule(path, field, stdout string) fakeRule {
	return fakeRule{Args: fieldArgs(path, field), Stdout: stdout}
}

func passwordRef(path string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path}
}

func fieldRef(path, field string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}
}

// testGopass has limits short enough for tests but far above a normal call.
func testGopass() *Gopass {
	return &Gopass{
		neverPromptCommandLimit: 10 * time.Second,
		neverPromptBatchLimit:   20 * time.Second,
		interactiveCommandLimit: 10 * time.Second,
		waitDelay:               time.Second,
	}
}

func argsOf(calls []fakeCall) [][]string {
	out := make([][]string, len(calls))
	for i, c := range calls {
		out[i] = c.Args
	}
	return out
}

// waitForPID reads a pid file the fake writes, and registers a kill of that
// process so no test leaves it behind.
func waitForPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, convErr := strconv.Atoi(string(data))
			if convErr != nil {
				t.Fatal(convErr)
			}
			t.Cleanup(func() { killProcess(pid) })
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid file %s", path)
	return 0
}

func killProcess(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

func waitUntilGone(t *testing.T, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

func assertNoValue(t *testing.T, err error, values ...string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, v := range values {
		if strings.Contains(err.Error(), v) {
			t.Fatalf("error contains a value %q: %v", v, err)
		}
	}
	var refErr *RefError
	if errors.As(err, &refErr) {
		for _, v := range values {
			if strings.Contains(refErr.Detail, v) {
				t.Fatalf("detail contains a value %q: %q", v, refErr.Detail)
			}
		}
	}
}

func lookupLogged(env []string, name string) (string, bool) { return execpath.LookupEnv(env, name) }
