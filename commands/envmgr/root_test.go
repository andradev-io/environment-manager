package envmgr

import (
	"bytes"
	"strings"
	"testing"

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
		if _, _, err := execRoot(t, g...); err != nil {
			t.Errorf("bare %s: %v", name, err)
		}
	}
}
