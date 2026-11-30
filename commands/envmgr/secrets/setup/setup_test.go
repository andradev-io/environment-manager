package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) { os.Exit(resolvetest.Main(m, &fakeGopass)) }

const secretURL = "https://user:FAKE-TOKEN@example.invalid/store.git"

func noStore() []resolvetest.Rule {
	return []resolvetest.Rule{resolvetest.Version(), {Args: []string{"ls", "--flat"}, Exit: 6}}
}

type result struct {
	stdout, stderr string
	err            error
}

func (r result) all() string {
	s := r.stdout + r.stderr
	if r.err != nil {
		s += r.err.Error()
	}
	return s
}

// execute runs the command. With terminal, stdin and stderr are files that
// count as terminals; otherwise stdin is a plain reader.
func execute(t *testing.T, terminal bool, args ...string) result {
	t.Helper()
	t.Setenv("ENVMGR_HOME", t.TempDir())
	os.Unsetenv("ENVMGR_PROFILE")
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	parent := &cobra.Command{Use: "secrets"}
	root.AddCommand(parent)
	CreateCommand(&context.EnvContext{}, parent)
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	dir := t.TempDir()
	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	root.SetErr(errFile)
	if terminal {
		in, err := os.Create(filepath.Join(dir, "stdin"))
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		root.SetIn(in)
		old := isTerminal
		isTerminal = func(*os.File) bool { return true }
		t.Cleanup(func() { isTerminal = old })
	} else {
		root.SetIn(strings.NewReader(""))
	}
	root.SetArgs(append([]string{"secrets", "setup"}, args...))
	runErr := root.Execute()
	data, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return result{stdout: stdout.String(), stderr: string(data), err: runErr}
}

func ranSetup(s *resolvetest.Script) []resolvetest.Call {
	var calls []resolvetest.Call
	for _, c := range s.Calls() {
		if len(c.Args) > 0 && (c.Args[0] == "setup" || c.Args[0] == "clone") {
			calls = append(calls, c)
		}
	}
	return calls
}

func TestSetupRunsGopassSetupOnTheTerminal(t *testing.T) {
	s := fakeGopass.Use(t, append(noStore(), resolvetest.Rule{Args: []string{"setup"}, Stdout: "FAKE-SETUP-STDOUT\n", Stderr: "FAKE-SETUP-STDERR\n"})...)
	t.Setenv("GOPASS_DEBUG", "true")
	t.Setenv("GOPASS_DEBUG_LOG", filepath.Join(t.TempDir(), "log"))
	r := execute(t, true)
	if r.err != nil || r.stdout != "" {
		t.Fatalf("err %v stdout %q stderr %q", r.err, r.stdout, r.stderr)
	}
	for _, want := range []string{"envmgr: running gopass setup; envmgr does not copy or upload your private key", "FAKE-SETUP-STDOUT", "FAKE-SETUP-STDERR", "gopass setup finished"} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr %q lacks %q", r.stderr, want)
		}
	}
	calls := ranSetup(s)
	if len(calls) != 1 || !slices.Equal(calls[0].Args, []string{"setup"}) {
		t.Fatalf("calls %+v", s.Calls())
	}
	if _, ok := calls[0].Lookup("GOPASS_DEBUG"); ok {
		t.Fatal("GOPASS_DEBUG reached gopass setup")
	}
	if _, ok := calls[0].Lookup("GOPASS_DEBUG_LOG"); ok {
		t.Fatal("GOPASS_DEBUG_LOG reached gopass setup")
	}
	if calls[0].NeverPrompt() {
		t.Fatal("setup ran in never-prompt mode; the user must be able to answer")
	}
}

func TestSetupClonesWithoutEchoingTheURL(t *testing.T) {
	s := fakeGopass.Use(t, append(noStore(), resolvetest.Rule{Args: []string{"clone", secretURL}, Stdout: "cloned\n"})...)
	r := execute(t, true, "--clone", secretURL)
	if r.err != nil || r.stdout != "" {
		t.Fatalf("err %v stdout %q stderr %q", r.err, r.stdout, r.stderr)
	}
	if strings.Contains(r.all(), "FAKE-TOKEN") || !strings.Contains(r.stderr, "running gopass clone;") {
		t.Fatalf("stderr %q", r.stderr)
	}
	if calls := ranSetup(s); len(calls) != 1 || !slices.Equal(calls[0].Args, []string{"clone", secretURL}) {
		t.Fatalf("calls %+v", s.Calls())
	}
}

func TestSetupReportsTheExitCode(t *testing.T) {
	fakeGopass.Use(t, append(noStore(), resolvetest.Rule{Args: []string{"setup"}, Exit: 3})...)
	r := execute(t, true)
	if r.err == nil || !strings.Contains(r.err.Error(), "gopass setup ended with exit code 3") || r.stdout != "" {
		t.Fatalf("err %v stdout %q", r.err, r.stdout)
	}
}

func TestSetupRefusesAnExistingStore(t *testing.T) {
	s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("a"))
	r := execute(t, true)
	if r.err == nil || r.err.Error() != "gopass already has a store; manage it with gopass" || r.stdout != "" {
		t.Fatalf("err %v stdout %q", r.err, r.stdout)
	}
	if len(ranSetup(s)) != 0 {
		t.Fatal("setup ran over an existing store")
	}
}

func TestSetupRefusesGopassThatIsNotReady(t *testing.T) {
	cases := map[string][]resolvetest.Rule{
		"too old":   {{Args: []string{"--version"}, Stdout: "gopass 1.15.0 (x)\n"}},
		"unrelated": {{Args: []string{"--version"}, Stdout: "gopass - GTK+ password manager\n"}},
		"failed":    {resolvetest.Version(), {Args: []string{"ls", "--flat"}, Exit: 1, Stderr: "boom\x1b[2J\xe2\x80\xae"}},
	}
	for name, rules := range cases {
		t.Run(name, func(t *testing.T) {
			s := fakeGopass.Use(t, append(rules, resolvetest.Rule{Args: []string{"setup"}})...)
			r := execute(t, true)
			if r.err == nil || !strings.Contains(r.err.Error(), "nothing was run") || r.stdout != "" {
				t.Fatalf("err %v stdout %q", r.err, r.stdout)
			}
			if strings.ContainsAny(r.all(), "\x1b\xe2\x80\xae") {
				t.Fatalf("unescaped text %q", r.all())
			}
			if len(ranSetup(s)) != 0 {
				t.Fatal("setup ran")
			}
		})
	}
}

func TestSetupNeedsATerminal(t *testing.T) {
	s := fakeGopass.Use(t, noStore()...)
	r := execute(t, false)
	if r.err == nil || !strings.Contains(r.err.Error(), "needs a terminal on stdin and stderr") || r.stdout != "" {
		t.Fatalf("err %v stdout %q", r.err, r.stdout)
	}
	if len(s.Calls()) != 0 {
		t.Fatalf("gopass ran without a terminal: %+v", s.Calls())
	}
}

func TestSetupRefusesBadCloneURLs(t *testing.T) {
	for _, url := range []string{"", "   ", "-uhttps://x", "https://x/\x1b[2Jy", "https://FAKE-TOKEN@x/\xe2\x80\xaey"} {
		t.Run(url, func(t *testing.T) {
			s := fakeGopass.Use(t, noStore()...)
			r := execute(t, true, "--clone="+url)
			if r.err == nil || !strings.Contains(r.err.Error(), "clone URL cannot be used") || r.stdout != "" {
				t.Fatalf("err %v stdout %q stderr %q", r.err, r.stdout, r.stderr)
			}
			if strings.Contains(r.all(), "FAKE-TOKEN") || strings.ContainsAny(r.all(), "\x1b\xe2\x80\xae") || (strings.TrimSpace(url) != "" && strings.Contains(r.all(), url)) {
				t.Fatalf("the URL was echoed: %q", r.all())
			}
			if len(s.Calls()) != 0 {
				t.Fatalf("gopass ran: %+v", s.Calls())
			}
		})
	}
}

func TestSetupWithoutGopass(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := execute(t, true)
	if r.err == nil || r.stdout != "" || !strings.Contains(r.stderr, "gopass was not found: install gopass 1.17.0 or newer") || !strings.Contains(r.stderr, "different tool") {
		t.Fatalf("err %v stdout %q stderr %q", r.err, r.stdout, r.stderr)
	}
}
