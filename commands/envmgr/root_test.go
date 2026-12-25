package envmgr

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/spf13/cobra"
)

func execRoot(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("ENVMGR_HOME", t.TempDir())
	root := CreateCommand()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), errb.String(), err
}

// A typo must fail, and print nothing on stdout, which a shell may evaluate.
func TestUnknownCommandFails(t *testing.T) {
	for _, args := range [][]string{{"definitely-not-a-command"}, {"usee", "dev"}, {""}} {
		out, errOut, err := execRoot(t, args...)
		if err == nil {
			t.Errorf("%q: no error", args)
			continue
		}
		if want := `unknown command "` + args[0] + `" for "envmgr"`; !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %q, want %q in it", args, err, want)
		}
		if !strings.Contains(err.Error(), "envmgr --help") {
			t.Errorf("%q: error %q gives no way to the help", args, err)
		}
		if out != "" {
			t.Errorf("%q: stdout %q (stderr %q)", args, out, errOut)
		}
	}
}

func TestUnknownCommandSuggestsTheClosestOne(t *testing.T) {
	_, _, err := execRoot(t, "versoin")
	if err == nil || !strings.Contains(err.Error(), "Did you mean this?\n\tversion") {
		t.Fatalf("error %v, want a suggestion of version", err)
	}
}

func TestCompletionPrintsAScriptForEachShell(t *testing.T) {
	for shell, marker := range map[string]string{
		"bash":       "__start_envmgr",
		"zsh":        "#compdef envmgr",
		"fish":       "complete -c envmgr",
		"powershell": "Register-ArgumentCompleter",
	} {
		out, _, err := execRoot(t, "completion", shell)
		if err != nil {
			t.Errorf("%s: %v", shell, err)
		}
		if !strings.Contains(out, marker) {
			t.Errorf("%s: no %q in %d bytes of output", shell, marker, len(out))
		}
	}
}

func TestCompletionRefusesBadArguments(t *testing.T) {
	for _, args := range [][]string{{"completion"}, {"completion", "tcsh"}, {"completion", "bash", "zsh"}} {
		out, _, err := execRoot(t, args...)
		if err == nil {
			t.Errorf("%q: no error", args)
		}
		if strings.Contains(out, "__start_envmgr") {
			t.Errorf("%q: printed a script", args)
		}
	}
}

// The scripts ask envmgr for candidates through the hidden __complete command,
// and `help` still works; neither may be taken for an unknown command.
func TestHiddenCompleteAndHelpStillWork(t *testing.T) {
	out, _, err := execRoot(t, "__complete", "vers")
	if err != nil || !strings.Contains(out, "version") {
		t.Errorf("__complete: %v, %q", err, out)
	}
	for _, args := range [][]string{{"help"}, {"help", "version"}, {"--help"}} {
		if out, errOut, err := execRoot(t, args...); err != nil || !strings.Contains(out+errOut, "version") {
			t.Errorf("%q: %v, %q %q", args, err, out, errOut)
		}
	}
}

// groups lists every command below the root that has subcommands.
func groups(c *cobra.Command) (paths [][]string) {
	for _, sub := range c.Commands() {
		if sub.HasSubCommands() {
			paths = append(paths, strings.Fields(sub.CommandPath())[1:])
			paths = append(paths, groups(sub)...)
		}
	}
	return paths
}

// A typo under any command group must fail too, not print the help and exit 0.
// Stdout is not checked here: groups with their own argument check let cobra
// print the usage, which goes to stderr unless a test calls SetOut.
func TestUnknownSubcommandFailsInEveryGroup(t *testing.T) {
	all := groups(CreateCommand())
	if len(all) < 7 {
		t.Fatalf("only found the groups %q", all)
	}
	for _, g := range all {
		name := strings.Join(g, " ")
		_, _, err := execRoot(t, append(append([]string{}, g...), "zzz")...)
		if err == nil {
			t.Errorf("%s zzz: no error", name)
			continue
		}
		if want := `unknown command "zzz" for "envmgr ` + name + `"`; !strings.Contains(err.Error(), want) {
			t.Errorf("%s zzz: error %q, want %q in it", name, err, want)
		}
		// `prompt` needs a shell: its output is evaluated, so a bare one
		// fails rather than printing its help there.
		if _, _, err := execRoot(t, g...); (err != nil) != (name == "prompt") {
			t.Errorf("bare %s: %v", name, err)
		}
	}
}

// runMain runs args through the real root command and then does with the
// error what main does: exitcode.Report on the same stderr. It returns both
// streams, the error and the exit code.
func runMain(t *testing.T, args ...string) (stdout, stderr string, err error, code int) {
	t.Helper()
	t.Setenv("ENVMGR_HOME", t.TempDir())
	root := CreateCommand()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	// Never nil: cobra would read the test binary's own arguments instead.
	root.SetArgs(append([]string{}, args...))
	err = root.Execute()
	code = exitcode.Report(&errb, err)
	return out.String(), errb.String(), err, code
}

// wantPrintedOnce fails unless err's text is on stderr exactly once, without
// cobra's "Error:" line, and the exit code is want.
func wantPrintedOnce(t *testing.T, args []string, stderr string, err error, code, want int) {
	t.Helper()
	if err == nil {
		t.Fatalf("%q: no error", args)
	}
	if n := strings.Count(stderr, err.Error()); n != 1 {
		t.Errorf("%q: the error is on stderr %d times, want once:\n%s", args, n, stderr)
	}
	if strings.Contains(stderr, "Error:") {
		t.Errorf("%q: cobra printed the error as well:\n%s", args, stderr)
	}
	if code != want {
		t.Errorf("%q: exit code %d, want %d", args, code, want)
	}
}

// Every command's returned error is printed once, by main: cobra's own
// "Error: ..." line is silenced for every subcommand, the exit codes stay,
// and a command that shows its usage on an error still does.
func TestFailingCommandPrintsItsErrorOnce(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		want      string // in the error
		code      int
		withUsage bool // the command lets cobra print its usage
	}{
		{[]string{"parent", "webhook", "add", "--url", "https://example.com/hook", "--event", "machine.online"}, "--name is required", exitcode.Failed, false},
		{[]string{"parent", "agents", "--no-such-flag"}, "unknown flag: --no-such-flag", exitcode.Failed, false},
		{[]string{"parent", "inventory"}, "accepts 1 arg(s), received 0", exitcode.Failed, false},
		{[]string{"completion", "tcsh"}, `invalid argument "tcsh" for "envmgr completion"`, exitcode.Failed, true},
		{[]string{"setup", "--no-such-flag"}, "no-such-flag", exitcode.Refused, false},
		{[]string{"definitely-not-a-command"}, `unknown command "definitely-not-a-command" for "envmgr"`, exitcode.Failed, false},
		{[]string{"parent", "zzz"}, `unknown command "zzz" for "envmgr parent"`, exitcode.Failed, false},
	} {
		out, stderr, err, code := runMain(t, tc.args...)
		wantPrintedOnce(t, tc.args, stderr, err, code, tc.code)
		if err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: error %q, want %q in it", tc.args, err, tc.want)
		}
		// Cobra writes the usage to the writer SetOut gave (stderr in main).
		if usage := strings.Contains(out, "Usage:"); usage != tc.withUsage {
			t.Errorf("%q: usage printed %v, want %v:\n%s", tc.args, usage, tc.withUsage, out)
		}
	}
}

// stubBareRun makes a bare "envmgr" run as in a terminal, with offer as the
// setup offer and tuiRun as the TUI, until the test ends.
func stubBareRun(t *testing.T, offer func(*cobra.Command) (bool, error), tuiRun func(*cobra.Command, string) error) {
	t.Helper()
	launch, oldOffer, oldTUI := shouldLaunchTUI, offerSetup, runTUI
	t.Cleanup(func() { shouldLaunchTUI, offerSetup, runTUI = launch, oldOffer, oldTUI })
	shouldLaunchTUI = func() bool { return true }
	offerSetup = offer
	runTUI = tuiRun
}

// A bare "envmgr" in a terminal returns the error of the wizard or the TUI
// to main, which prints it once and exits with its code; it never exits
// itself, prints nothing of its own and shows no usage.
func TestBareRunReturnsWizardAndTUIErrorsToMain(t *testing.T) {
	noTUI := func(*cobra.Command, string) error {
		t.Error("the TUI opened after the wizard ran")
		return nil
	}
	for _, tc := range []struct {
		name   string
		offer  func(*cobra.Command) (bool, error)
		tuiRun func(*cobra.Command, string) error
		code   int
		text   string // the error text main prints; "" prints nothing
	}{
		{"wizard needs a person",
			func(*cobra.Command) (bool, error) {
				return true, exitcode.New(exitcode.NeedsPerson, errors.New("the wizard needs you"))
			}, noTUI, exitcode.NeedsPerson, "the wizard needs you"},
		{"wizard interrupted, already reported",
			func(*cobra.Command) (bool, error) { return true, exitcode.New(exitcode.Interrupted, nil) },
			noTUI, exitcode.Interrupted, ""},
		{"wizard done",
			func(*cobra.Command) (bool, error) { return true, nil }, noTUI, exitcode.OK, ""},
		{"TUI fails",
			func(*cobra.Command) (bool, error) { return false, nil },
			func(*cobra.Command, string) error { return errors.New("no room for the TUI") },
			exitcode.Failed, "no room for the TUI"},
		{"TUI closed",
			func(*cobra.Command) (bool, error) { return false, nil },
			func(*cobra.Command, string) error { return nil }, exitcode.OK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubBareRun(t, tc.offer, tc.tuiRun)
			out, stderr, err, code := runMain(t)
			if code != tc.code {
				t.Errorf("exit code %d (%v), want %d", code, err, tc.code)
			}
			if tc.text == "" {
				if stderr != "" {
					t.Errorf("stderr %q, want nothing", stderr)
				}
			} else {
				wantPrintedOnce(t, nil, stderr, err, code, tc.code)
				if stderr != tc.text+"\n" {
					t.Errorf("stderr %q, want only %q", stderr, tc.text+"\n")
				}
			}
			if out != "" {
				t.Errorf("stdout %q, want nothing (no usage, no help)", out)
			}
		})
	}
}

func TestCompletionOutputWritesTheFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ".envmgr-completion")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execRoot(t, "completion", "zsh", "--output", file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "#compdef") {
		t.Error("the script was printed as well as written")
	}
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), "#compdef envmgr") {
		t.Fatalf("file: %v, %d bytes", err, len(b))
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("a temporary file was left behind: %v", entries)
	}
	if _, _, err := execRoot(t, "completion", "zsh", "--output", dir); err == nil {
		t.Error("a folder was accepted as the output")
	}
}
