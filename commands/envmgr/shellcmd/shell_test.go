package shellcmd

import (
	"bytes"
	stdcontext "context"
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/internal/subshell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// setup isolates a test: temporary homes and temp folder, no inherited envmgr
// or shell state. It returns the profile store, the user's home and the temp
// folder.
func setup(t *testing.T) (*profile.Store, string, string) {
	t.Helper()
	for _, e := range os.Environ() {
		n, _, _ := strings.Cut(e, "=")
		u := strings.ToUpper(n)
		if strings.HasPrefix(u, "ENVMGR_") || u == "ZDOTDIR" || u == "HISTFILE" || u == "BASH_ENV" || u == "XDG_CONFIG_HOME" {
			t.Setenv(n, "") // restored after the test
			_ = os.Unsetenv(n)
		}
	}
	store, home, tmp := &profile.Store{Dir: t.TempDir()}, t.TempDir(), t.TempDir()
	t.Setenv("ENVMGR_HOME", store.Dir)
	for _, n := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(n, home)
	}
	for _, n := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(n, tmp)
	}
	return store, home, tmp
}

func save(t *testing.T, store *profile.Store, name string, vars map[string]string) {
	t.Helper()
	for k, v := range vars {
		if err := store.SetVar(name, k, v); err != nil {
			t.Fatal(err)
		}
	}
}

func execute(stdin io.Reader, args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetIn(stdin)
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"shell"}, args...))
	err := root.ExecuteContext(stdcontext.Background())
	return out.String(), errb.String(), err
}

func replace[T any](t *testing.T, target *T, with T) {
	old := *target
	*target = with
	t.Cleanup(func() { *target = old })
}

func environ(cmd *exec.Cmd) map[string]string {
	env := map[string]string{}
	for _, e := range cmd.Env {
		if i := strings.IndexByte(e, '='); i > 0 {
			env[e[:i]] = e[i+1:]
		}
	}
	return env
}

// startFake replaces the shell and its start; it returns where the started
// command is kept and the exit code envmgr used (-1: none).
func startFake(t *testing.T, kind shell.Kind, result error) (**exec.Cmd, *int) {
	var started *exec.Cmd
	code := -1
	replace(t, &choose, func(string) (subshell.Choice, error) {
		return subshell.Choice{Kind: kind, Path: "/fake/shell"}, nil
	})
	replace(t, &start, func(c *exec.Cmd) error { started = c; return result })
	replace(t, &exit, func(c int) { code = c })
	return &started, &code
}

func TestShellStartsWithTheProfile(t *testing.T) {
	store, _, tmp := setup(t)
	save(t, store, "dev", map[string]string{"URL": "dev url", "TOKEN": "t"})
	started, code := startFake(t, shell.Bash, nil)
	// Another profile is active, and envmgr shell runs inside another one.
	for n, v := range map[string]string{
		"URL": "old url", "OLD": "old", "ENVMGR_PROFILE": "other", "ENVMGR_VARS": "OLD,URL", "ENVMGR_PREV_URL": "orig url",
		"ENVMGR_SHELL_SET_OLD": "leak", "ENVMGR_SHELL_ZDOTDIR": "leak",
	} {
		t.Setenv(n, v)
	}
	out, errOut, err := execute(strings.NewReader(""), "dev")
	if err != nil || out != "" || *code != -1 {
		t.Fatalf("out %q err %v code %d", out, err, *code)
	}
	if want := "envmgr: shell with profile \"dev\" (2 variables): starting shell; \"exit\" returns\n"; errOut != want {
		t.Errorf("stderr %q, want %q", errOut, want)
	}
	env := environ(*started)
	for n, want := range map[string]string{
		"URL": "dev url", "TOKEN": "t", "ENVMGR_PROFILE": "dev", "ENVMGR_VARS": "TOKEN,URL", "ENVMGR_PINNED": "1",
		"ENVMGR_PREV_URL": "orig url", "ENVMGR_SHELL_SET_URL": "dev url", "ENVMGR_SHELL_PREV_URL": "orig url",
	} {
		if env[n] != want {
			t.Errorf("%s = %q, want %q", n, env[n], want)
		}
	}
	for _, n := range []string{"OLD", "ENVMGR_PREV_TOKEN", "ENVMGR_SHELL_PREV_TOKEN", "ENVMGR_SHELL_SET_OLD", "ENVMGR_SHELL_ZDOTDIR"} {
		if v, ok := env[n]; ok {
			t.Errorf("%s = %q reached the shell", n, v)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("temporary startup files left: %v", left)
	}
	// The store holds the profile and nothing else (no selection, no hosts state).
	if files, _ := os.ReadDir(store.Dir); len(files) != 1 || files[0].Name() != "profiles" {
		t.Errorf("envmgr home: %v", files)
	}
}

func TestShellHostsAreOnlyMentioned(t *testing.T) {
	store, _, _ := setup(t)
	p := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Hosts: []profile.HostEntry{{IP: "10.0.0.5", Names: []string{"api.local"}}}}
	if err := store.Save(p); err != nil {
		t.Fatal(err)
	}
	startFake(t, shell.Cmd, nil)
	_, errOut, err := execute(strings.NewReader(""), "dev")
	if err != nil || !strings.Contains(errOut, "(1 entry) are not applied") || !strings.Contains(errOut, "envmgr hosts apply dev") || !strings.Contains(errOut, "(1 variable)") {
		t.Fatalf("stderr %q, err %v", errOut, err)
	}
}

func TestShellErrorsStartNothing(t *testing.T) {
	store, _, tmp := setup(t)
	save(t, store, "dev", map[string]string{"A": "1"})
	started, _ := startFake(t, shell.Bash, nil)
	if _, _, err := execute(strings.NewReader(""), "nope"); err == nil || !strings.Contains(err.Error(), `profile "nope" not found`) {
		t.Errorf("unknown profile: %v", err)
	}
	if _, _, err := execute(strings.NewReader("")); err == nil {
		t.Error("no profile accepted")
	}
	replace(t, &choose, func(string) (subshell.Choice, error) { return subshell.Choice{}, errors.New("no shell") })
	if _, _, err := execute(strings.NewReader(""), "dev"); err == nil || err.Error() != "no shell" {
		t.Errorf("no shell: %v", err)
	}
	if *started != nil {
		t.Error("a shell was started")
	}
	// A shell that cannot start is an error, and its startup files are removed.
	startFake(t, shell.Bash, exec.ErrNotFound)
	if _, _, err := execute(strings.NewReader(""), "dev"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("start failure: %v", err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("temporary startup files left: %v", left)
	}
}

func TestShellUnsupportedSuggestsRun(t *testing.T) {
	store, _, _ := setup(t)
	save(t, store, "dev", map[string]string{"A": "1"})
	started, _ := startFake(t, shell.Bash, nil)
	linux := subshell.Machine{GOOS: "linux", Env: []string{"SHELL=/usr/bin/nu"}}
	replace(t, &choose, linux.Choose)
	for flag, want := range map[string]string{"": "envmgr run dev -- nu", "tcsh": "envmgr run dev -- tcsh"} {
		out, _, err := execute(strings.NewReader(""), "dev", "--shell", flag)
		if err == nil || out != "" || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("--shell %q: out %q err %v", flag, out, err)
		}
	}
	if *started != nil {
		t.Error("a shell was started")
	}
}

func TestShellFlagCompletion(t *testing.T) {
	setup(t)
	out, _, err := execute(strings.NewReader(""), "dev")
	if err == nil {
		t.Fatalf("profile found in an empty store: %q", out)
	}
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var b bytes.Buffer
	root.SetOut(&b)
	root.SetErr(io.Discard)
	root.SetArgs([]string{cobra.ShellCompRequestCmd, "shell", "dev", "--shell", ""})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(b.String()); !reflect.DeepEqual(got[:len(got)-1], shell.Names) {
		t.Errorf("--shell offers %q", got)
	}
}
