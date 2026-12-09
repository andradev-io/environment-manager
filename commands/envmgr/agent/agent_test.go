package agent

import (
	"bytes"
	ctx "context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	remote "github.com/andradev-io/environment-manager/internal/remote"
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
		{"agent", "allow"},
		{"agent", "deny"},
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

// stubLoop replaces how RunLoop runs the agent (it records the agent and
// returns at once: no network) and what the privilege detection says.
func stubLoop(t *testing.T, privileged bool) *[]*remote.Agent {
	t.Helper()
	oldRun, oldPriv := runAgent, detectPrivileged
	var got []*remote.Agent
	runAgent = func(_ ctx.Context, a *remote.Agent) error {
		got = append(got, a)
		return nil
	}
	detectPrivileged = func() bool { return privileged }
	t.Cleanup(func() { runAgent, detectPrivileged = oldRun, oldPriv })
	return &got
}

// RunLoop, as `envmgr join` calls it, gives the agent the folder its
// binding was saved in (BindingDir: without it every dotfiles job is
// refused) and the privilege detected at start; its connect line and the
// agent's state reports print the parent's texts escaped.
func TestRunLoopWiresBindingDirAndPrivileged(t *testing.T) {
	for _, privileged := range []bool{false, true} {
		home := t.TempDir()
		t.Setenv("ENVMGR_HOME", home)
		got := stubLoop(t, privileged)
		p := newFakeParent(t)
		b := p.binding(hostileLabel)
		b.Name = "kid\x1b[31m"
		cmd := &cobra.Command{}
		var errOut bytes.Buffer
		cmd.SetErr(&errOut)
		cmd.SetOut(&bytes.Buffer{})
		if err := RunLoop(cmd, b); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 1 {
			t.Fatalf("the agent ran %d times", len(*got))
		}
		a := (*got)[0]
		if want := filepath.Join(home, "agent"); a.BindingDir != want {
			t.Fatalf("BindingDir %q, want %q", a.BindingDir, want)
		}
		if a.Privileged != privileged {
			t.Fatalf("Privileged %v, want %v", a.Privileged, privileged)
		}
		if a.OnState == nil {
			t.Fatal("no state reports")
		}
		a.OnState("disconnected: " + hostileLabel)
		checkEscaped(t, "the connect line and the state report", errOut.String())
		if strings.Contains(errOut.String(), "\x1b[31m") {
			t.Fatalf("the name was printed unescaped: %q", errOut.String())
		}
		if !strings.Contains(errOut.String(), "connecting to parent") || !strings.Contains(errOut.String(), "stopped") {
			t.Fatalf("stderr %q", errOut.String())
		}
	}
}

// `envmgr agent run` runs the loop for the folder it read the binding from,
// and says what an allowed dotfiles grant means for this agent: usable, or
// refused because the agent is privileged.
func TestAgentRunSaysWhatTheDotfilesGrantDoes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		allowed    bool
		privileged bool
		want, not  string
	}{
		{name: "not allowed", not: "dotfiles"},
		{name: "allowed", allowed: true, want: "this parent may check, pull, link and unlink the registered dotfiles repository", not: "refuses every dotfiles job"},
		{name: "allowed but privileged", allowed: true, privileged: true, want: "runs as root, elevated or as a service, so it refuses every dotfiles job", not: "may check, pull"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			got := stubLoop(t, tc.privileged)
			p := newFakeParent(t)
			b := p.binding("hub")
			var dir string
			if tc.allowed {
				dir = withAllowance(t, b, time.Now().Add(-time.Hour))
			} else {
				dir = bound(t, b)
			}
			out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "run")
			if err != nil {
				t.Fatal(err)
			}
			if len(*got) != 1 || (*got)[0].BindingDir != dir || (*got)[0].Privileged != tc.privileged {
				t.Fatalf("agent %+v, want BindingDir %q", *got, dir)
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			if tc.want != "" && !strings.Contains(errOut, tc.want) {
				t.Fatalf("stderr %q, want %q", errOut, tc.want)
			}
			if strings.Contains(errOut, tc.not) {
				t.Fatalf("stderr %q has %q", errOut, tc.not)
			}
		})
	}
}

// The agent's log goes through printableLines: each line escaped, its
// newline kept, an inner newline escaped so the parent's text cannot start
// a line of its own.
func TestPrintableLines(t *testing.T) {
	var buf bytes.Buffer
	w := printableLines{w: &buf}
	in := "inventory upload failed: " + hostileLabel + "\n"
	n, err := w.Write([]byte(in))
	if err != nil || n != len(in) {
		t.Fatalf("Write: %d %v", n, err)
	}
	if !strings.HasSuffix(buf.String(), "\n") || strings.Count(buf.String(), "\n") != 1 {
		t.Fatalf("lines: %q", buf.String())
	}
	checkEscaped(t, "the agent log", buf.String())
	buf.Reset()
	if _, err := w.Write([]byte("plain line\n")); err != nil || buf.String() != "plain line\n" {
		t.Fatalf("a clean line changed: %q %v", buf.String(), err)
	}
}
