package tui

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/types/context"
)

// Admin panel phase F (fix round FX-C): the help of `envmgr tui` names the
// Requests tab, its badge, and the two hand-offs it makes (a to approve, x
// to reject), and says the UI installs nothing itself. Building the command
// starts nothing.
func TestTUIHelpNamesTheRequestsTab(t *testing.T) {
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	cmd, _, err := root.Find([]string{"tui"})
	if err != nil || cmd.Name() != "tui" {
		t.Fatalf("find: %v %v", cmd, err)
	}
	long := strings.Join(strings.Fields(cmd.Long), " ")
	for _, want := range []string{
		"The Requests tab lists the package requests the parent sent to this machine",
		"its title counts those awaiting approval",
		`a hands the terminal to "envmgr packages pending approve <id>", which shows the full review and asks`,
		`x to "envmgr packages pending reject <id>"`,
		"Nothing is installed from the UI itself.",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("the tui help lacks %q:\n%s", want, cmd.Long)
		}
	}
}
