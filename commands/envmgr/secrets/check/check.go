// Package check implements `envmgr secrets check`: is each secret reference
// of the profiles listed by gopass, and optionally readable. Values that are
// read are thrown away at once and never printed.
package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/internal/out"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
	envcontext "github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *envcontext.EnvContext
	parentCommand *cobra.Command
	decrypt       bool
	noPrompt      bool
	// env is where gopass comes from (the zero value: the real gopass in the
	// clean environment).
	env secretcheck.Env
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	if c.noPrompt && !c.decrypt {
		return errors.New("--no-prompt only applies to --decrypt (without --decrypt nothing is read and gopass never prompts)")
	}
	store, err := profile.NewStore()
	if err != nil {
		return errors.New(out.Err(err))
	}
	stderr := cmd.ErrOrStderr()
	opts := secretcheck.CheckOptions{Profiles: args, Decrypt: c.decrypt, Mode: secrets.NeverPrompt}
	if c.decrypt && !c.noPrompt {
		stdin, _ := cmd.InOrStdin().(*os.File)
		opts.Mode = resolve.TerminalMode(stdin)
		if opts.Mode == secrets.Interactive {
			opts.Stdin, opts.Stderr = stdin, stderr
		}
	}
	report, err := secretcheck.Check(cmd.Context(), c.env, store, opts)
	if errors.Is(err, profile.ErrNotFound) {
		return fmt.Errorf("%s (see \"envmgr list\")", out.Err(err))
	}
	if err != nil && !isStopped(err) {
		return errors.New(out.Err(err))
	}
	out.Status(stderr, report.Status)
	write(stderr, report, opts)
	switch {
	case isStopped(err):
		return errors.New("the check was stopped before it finished")
	case !report.OK():
		return errors.New("secrets check found problems")
	}
	return nil
}

func isStopped(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// write lists each reference and problem, then a summary line.
func write(w io.Writer, r secretcheck.Report, o secretcheck.CheckOptions) {
	ready := r.Status.State == secretcheck.Ready
	listed, missing, readable, unreadable := 0, 0, 0, 0
	promptMayHelp := false
	for _, ref := range r.References {
		state := referenceState(ref, ready, o.Decrypt)
		out.Line(w, "%s %s %s: %s", out.Clean(ref.Profile), out.Clean(ref.Var), out.Describe(ref.Ref), state)
		switch ref.Listing {
		case secretcheck.Listed:
			listed++
		case secretcheck.Missing:
			missing++
		}
		switch ref.Decrypt {
		case secretcheck.Readable:
			readable++
		case secretcheck.Unreadable:
			unreadable++
			promptMayHelp = promptMayHelp || secrets.PromptMayHelp(ref.Err)
		}
	}
	for _, p := range r.Problems {
		out.Line(w, "%s: cannot read the profile: %s", out.Clean(p.Profile), out.Err(p.Err))
	}
	out.Line(w, "%s", summary(len(r.References), listed, missing, readable, unreadable, len(r.Problems), ready, o.Decrypt))
	if promptMayHelp && o.Mode == secrets.NeverPrompt {
		out.Line(w, "a passphrase prompt may help: run \"envmgr secrets check --decrypt\" in a terminal, without --no-prompt")
	}
}

func referenceState(ref secretcheck.Reference, ready, decrypt bool) string {
	switch {
	case !ready || ref.Listing == secretcheck.ListUnknown:
		return "not checked"
	case ref.Listing == secretcheck.Missing:
		return "MISSING: " + reason(ref)
	case ref.Decrypt == secretcheck.Readable:
		return "listed, readable"
	case ref.Decrypt == secretcheck.Unreadable:
		return "listed, UNREADABLE: " + reason(ref)
	case decrypt:
		return "listed, not tested"
	default:
		return "listed"
	}
}

func summary(total, listed, missing, readable, unreadable, problems int, ready, decrypt bool) string {
	s := out.Plural(total, "reference")
	switch {
	case total == 0:
	case !ready:
		s += ": not checked, gopass is not ready"
	default:
		s += fmt.Sprintf(": %d listed, %d missing", listed, missing)
		if decrypt {
			s += fmt.Sprintf(", %d readable, %d unreadable", readable, unreadable)
		}
	}
	if problems > 0 {
		s += "; " + out.Plural(problems, "profile") + " cannot be read"
	}
	return s
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:               "check [profile...] [--decrypt [--no-prompt]]",
		ValidArgsFunction: complete.Profiles,
		Short:             "Check that the secret references of profiles exist in gopass (optionally that they can be read)",
		Long: `Check the secret references of the named profiles (all profiles when none is
named): each reference is listed by "gopass ls --flat" or MISSING. Profiles
that cannot be read (bad JSON, an invalid reference) are reported too. An
unknown profile name is an error. Without --decrypt nothing is decrypted.

--decrypt also reads each listed reference and throws the value away at
once: the value is never printed, stored or logged. When stdin is a terminal
gopass may ask for the passphrase (the same rule as "envmgr use");
--no-prompt never lets it prompt. gopass is looked up in the environment
without the active profile, so a profile cannot choose it.

Everything is written to stderr; stdout stays empty. Exit code 0 when gopass
is ready, every profile can be read and every reference is listed (and
readable, with --decrypt); 1 otherwise. Ctrl-C stops the check and gopass.

  envmgr secrets check
  envmgr secrets check dev prod
  envmgr secrets check dev --decrypt
  envmgr secrets check --decrypt --no-prompt`,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineFlags() {
	c.cmd.Flags().BoolVar(&c.decrypt, "decrypt", false, "also read each reference (the value is thrown away, never printed)")
	c.cmd.Flags().BoolVar(&c.noPrompt, "no-prompt", false, "with --decrypt: never let gopass ask for a passphrase")
}

// CreateCommand builds `envmgr secrets check` and attaches it to
// parentCommand.
func CreateCommand(context *envcontext.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}

// reason is the escaped error of ref without the "VAR (reference): " prefix
// the line already shows.
func reason(ref secretcheck.Reference) string {
	if ref.Err == nil {
		return "unknown error"
	}
	msg := strings.TrimPrefix(ref.Err.Error(), ref.Var+" ("+ref.Ref.Describe()+"): ")
	return out.Clean(msg)
}
