package current

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	status        bool
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	name := os.Getenv(shell.EnvProfile)
	if name != "" {
		fmt.Fprintln(cmd.OutOrStdout(), name)
	}
	// The session mode goes to stderr (stdout stays the bare name for scripts):
	// always with --status, otherwise only when stderr is a terminal and there
	// is something to say (an active profile, or a selection not applied).
	notApplied := notAppliedSelection(shell.OSLookup)
	if c.status || ((name != "" || notApplied != "") && isTerminal(cmd.ErrOrStderr())) {
		fmt.Fprintln(cmd.ErrOrStderr(), modeLine(shell.OSLookup, notApplied))
	}
	return nil
}

// Mode describes how the session picks its profile: "(pinned)" when it chose
// one itself (use, TUI), "(following tray)" otherwise.
func Mode(lookup shell.LookupFunc) string {
	return modeLine(lookup, "")
}

func modeLine(lookup shell.LookupFunc, notApplied string) string {
	if shell.Pinned(lookup) {
		return "(pinned)"
	}
	if notApplied != "" {
		return fmt.Sprintf("(following tray; selected %q is not applied here: run envmgr follow)", notApplied)
	}
	return "(following tray)"
}

// notAppliedSelection is the machine-wide selection when a following shell
// does not have it (its hook failed, gave up, or no prompt has run yet), else
// "". It compares selected.json with the shell only: it runs no gopass and
// stores nothing. A selection that cannot be read, a hosts-only selection
// and a selected profile that no longer exists say nothing (sync would not
// apply them either).
func notAppliedSelection(lookup shell.LookupFunc) string {
	if shell.Pinned(lookup) {
		return ""
	}
	s, err := selected.New()
	if err != nil {
		return ""
	}
	sel, err := s.Get()
	if err != nil {
		return ""
	}
	want := sel.EnvProfile()
	if want == "" || want == shell.ReadState(lookup).Profile {
		return ""
	}
	if _, err := s.Profiles.Get(want); errors.Is(err, profile.ErrNotFound) {
		return ""
	}
	return want
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()))
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "current",
		Short: "Print the profile active in the current shell",
		Long: `Print the name of the profile active in the current shell (ENVMGR_PROFILE).
Prints nothing, and still exits 0, when no profile is active.

On stderr (when it is a terminal, or always with --status) it also says whether
the shell is "(pinned)" (it ran "envmgr use" or activated from the TUI, so the
machine-wide selection is ignored until "envmgr follow") or "(following tray)".
A following shell that does not have the selected profile (the hook could not
apply it, or no prompt has run yet) is told so, also when no profile is
active:
  (following tray; selected "prod" is not applied here: run envmgr follow)`,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
}

func (c *commandDefinition) defineFlags() {
	c.cmd.Flags().BoolVar(&c.status, "status", false, "also print (pinned) or (following tray) on stderr")
}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
