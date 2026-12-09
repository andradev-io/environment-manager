package agent

import (
	"bytes"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// newRoot attaches `agent` to a bare root, the way the binary does.
func newRoot() *cobra.Command {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	return root
}

// execute runs args against a fresh root and returns stdout, stderr and the
// error. Only the help and the unknown-subcommand paths are ever run here:
// never a real service install, uninstall or status query.
func execute(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := newRoot()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

// Every command under `agent` must be attached to it. The service group is
// built by hand, and a group that is only returned is unreachable: `envmgr
// agent service install` then resolves to `agent` itself.
func TestAgentCommandsReachable(t *testing.T) {
	root := newRoot()
	for _, path := range [][]string{
		{"agent", "run"},
		{"agent", "status"},
		{"agent", "leave"},
		{"agent", "service"},
		{"agent", "service", "install"},
		{"agent", "service", "uninstall"},
		{"agent", "service", "status"},
	} {
		// Find only resolves the command; nothing runs.
		found, rest, err := root.Find(path)
		if err != nil {
			t.Fatalf("%v: %v", path, err)
		}
		if want := "envmgr " + strings.Join(path, " "); found.CommandPath() != want || len(rest) != 0 {
			t.Errorf("%v resolves to %q with %q left over, want %q", path, found.CommandPath(), rest, want)
		}
	}
}

// A misspelled service subcommand is an error, never the group's help with
// exit 0 that a script would take for a successful install.
func TestAgentServiceRejectsUnknownSubcommand(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, typo := range []string{"instal", "uninstal", "stauts"} {
		_, _, err := execute(t, "agent", "service", typo)
		if err == nil || !strings.Contains(err.Error(), `unknown command "`+typo+`"`) || !strings.Contains(err.Error(), "envmgr agent service") {
			t.Errorf("agent service %s: %v", typo, err)
		}
	}
	// Without a subcommand the group shows its own help and succeeds.
	out, _, err := execute(t, "agent", "service")
	if err != nil || !strings.Contains(out, "envmgr agent service") || !strings.Contains(out, "install") {
		t.Errorf("agent service help: %v %q", err, out)
	}
}
