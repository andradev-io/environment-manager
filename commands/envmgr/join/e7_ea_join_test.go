package join

// E7 fix round, L-ea5: the "joined parent" line prints the parent's label
// and the address from the join code escaped, as the agent's connect line
// does, so a parent cannot rewrite the child's terminal or fake a line.

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentcmd "github.com/andradev-io/environment-manager/commands/envmgr/agent"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// hostileText holds an escape sequence, an OSC title, a bell, a line break
// that starts a fake line and a right-to-left override.
const hostileText = "evil\x1b[2J\x1b]0;pwned\x07\r\nfake: line‮"

// checkEscapedLine fails when s holds anything of hostileText unescaped.
func checkEscapedLine(t *testing.T, what, s string) {
	t.Helper()
	if strings.ContainsAny(s, "\x1b\a\r‮") || strings.Contains(s, "\nfake") {
		t.Errorf("%s printed the parent's text unescaped: %q", what, s)
	}
	if !strings.Contains(s, `\x1b[2J`) {
		t.Errorf("%s does not show the escaped text: %q", what, s)
	}
}

// runErr executes args and returns stderr and the error.
func runErr(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	agentcmd.CreateCommand(&context.EnvContext{}, root)
	var errOut bytes.Buffer
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return errOut.String(), err
}

// A parent whose label holds control characters: the joined line shows it
// escaped and quoted, on one line.
func TestJoinedLineEscapesTheParentsLabel(t *testing.T) {
	st := remote.NewHubState(filepath.Join(t.TempDir(), "parent"))
	rh, err := remote.StartHub(remote.HubConfig{State: st, Label: hostileText}, "127.0.0.1:0", remote.WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer rh.Close()
	t.Setenv("ENVMGR_HOME", t.TempDir()) // the child's home

	code, _, err := remote.CreateJoinCode(st, rh.Identity.Fingerprint, rh.PublicAddr, "", remote.RoleReadOnly, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	errOut, err := runErr(t, "join", code, "--name", "box", "--no-run")
	if err != nil {
		t.Fatalf("join: %v\n%s", err, errOut)
	}
	line, _, _ := strings.Cut(errOut, "\n")
	if !strings.HasPrefix(line, `joined parent "evil`) || !strings.Contains(line, `" (`+rh.PublicAddr+`) as "box" with role ro`) {
		t.Fatalf("joined line %q", line)
	}
	checkEscapedLine(t, "the joined line", errOut)
}

// The address comes from the join code, which the parent made: it is
// escaped too.
func TestJoinedLineEscapesTheAddress(t *testing.T) {
	line := joinedLine(&remote.Binding{Parent: "hub", Addr: "127.0.0.1:7777" + hostileText, Name: "box", Role: remote.RoleReadWrite})
	if !strings.HasPrefix(line, `joined parent "hub" (127.0.0.1:7777evil`) || !strings.HasSuffix(line, `) as "box" with role rw`+"\n") || strings.Count(line, "\n") != 1 {
		t.Fatalf("joined line %q", line)
	}
	checkEscapedLine(t, "the joined line", line)
}
