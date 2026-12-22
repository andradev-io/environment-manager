// Package synccmd implements `envmgr sync` (called by the shell hook) and the
// shared logic of `envmgr follow`.
package synccmd

import (
	stdcontext "context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	shellName     string
}

// stdinMode decides whether follow may prompt for a secret (tests replace it).
var stdinMode = resolve.TerminalMode

// Run prints on stdout the code that makes the calling shell match the
// machine-wide selection (only when something must change) and a one-line
// message on stderr when it changes something. With follow, the session's pin
// is ignored and cleared, and secrets may be prompted for when stdin is a
// terminal; sync (the prompt hook) never prompts and is bounded by the hook
// budget (see runHook). On error stdout stays empty.
func Run(cmd *cobra.Command, shellName string, follow bool) error {
	cmd.SilenceUsage = true
	kind, err := shell.Resolve(shellName)
	if err != nil {
		return err
	}
	s, err := selected.New()
	if err != nil {
		return err
	}
	if !follow {
		return runHook(cmd, kind, s)
	}
	s.Warn = cmd.ErrOrStderr()
	s.Resolver = resolve.ForStore(s.Profiles, s.Warn)
	s.Resolver.Prompting(stdinMode, cmd.InOrStdin(), cmd.ErrOrStderr())
	res, err := s.Sync(kind, shell.OSLookup, follow)
	if err != nil {
		return resolve.WithTerminalHint(err, followCommand(kind))
	}
	return report(cmd, s, res, follow)
}

// report writes the code of a successful sync on stdout and its messages on
// stderr. Only the goroutine that runs the command may call it.
func report(cmd *cobra.Command, s *selected.Selector, res selected.Result, follow bool) error {
	if _, err := io.WriteString(cmd.OutOrStdout(), res.Code); err != nil {
		return err
	}
	errw := cmd.ErrOrStderr()
	if res.Decision.Note != "" {
		fmt.Fprintln(errw, res.Decision.Note)
	}
	cur := shell.ReadState(shell.OSLookup).Profile
	switch res.Decision.Action {
	case selected.Activate:
		fmt.Fprintf(errw, "envmgr: activated profile %q (machine-wide selection)\n", res.Decision.Profile)
	case selected.Refresh:
		fmt.Fprintf(errw, "envmgr: refreshed profile %q (it changed)\n", res.Decision.Profile)
	case selected.Deactivate:
		if res.Decision.Note == "" && cur != "" {
			fmt.Fprintf(errw, "envmgr: deactivated profile %q (selection cleared)\n", cur)
		}
	}
	if follow {
		fmt.Fprintln(errw, "envmgr: this shell follows the machine-wide selection again")
	}
	// The hosts scope is never applied here (it needs administrator rights):
	// hint once per selection change.
	if hint := hostsapply.SyncHint(s.Profiles.Dir, res.Selection); hint != "" {
		fmt.Fprintln(errw, hint)
	}
	return nil
}

// notApplied explains a selected profile that the hook could not activate:
// its secrets could not be read without prompting, the hook budget ran out,
// it was interrupted, or resolving is switched off. This shell keeps what it
// had (the hook does not retry until the selection changes). Only follow is
// suggested: use would pin the shell. When a prompt cannot help (missing
// field, ...), the reference must be fixed first. Other errors are returned
// unchanged.
func notApplied(k shell.Kind, d selected.Decision, err error, budget time.Duration) error {
	if d.Action != selected.Activate && d.Action != selected.Refresh {
		// SyncContext fails before deciding when the selected profile
		// cannot be read; it is still a failed activation when the shell
		// would have activated it.
		if name, ok := unreadableSelection(err); ok {
			return notAppliedError(k, name, printable(withoutProfile(name, err)), "Fix it, then run: ")
		}
		return err
	}
	reason, next, ok := explain(d.Profile, err, budget)
	if !ok {
		return err
	}
	return notAppliedError(k, d.Profile, reason, next)
}

func notAppliedError(k shell.Kind, name, reason, next string) error {
	if name != "" && shell.ReadState(shell.OSLookup).Profile == name {
		return notRefreshedError(k, name, reason, next)
	}
	subject := fmt.Sprintf("profile %q", name)
	if name == "" {
		subject = "the selected profile"
	}
	return fmt.Errorf("envmgr: %s NOT applied (%s); %s. %s%s", subject, reason, stillHas(), next, followCommand(k))
}

// notRefreshedError is notApplied for a profile this shell already has: a
// pinned shell retries with use, since follow would unpin it.
func notRefreshedError(k shell.Kind, name, reason, next string) error {
	command := followCommand(k)
	if shell.Pinned(shell.OSLookup) {
		command = shell.EvalCommand(k, "envmgr use "+name+" --shell "+string(k))
	}
	return fmt.Errorf("envmgr: profile %q NOT refreshed (%s); this shell keeps the values it had. %s%s", name, reason, next, command)
}

// unreadableSelection reports whether err is the failure to read the
// selected profile (not a missing one) in a shell that would activate it
// (not pinned, another profile or none active): the selection and the
// profile are read again and err must be that same read error. A pinned
// shell, or one that already has the profile, keeps the error as it was.
func unreadableSelection(err error) (string, bool) {
	if err == nil || errors.Is(err, profile.ErrNotFound) {
		return "", false
	}
	s, serr := selected.New()
	if serr != nil {
		return "", false
	}
	sel, serr := s.Get()
	if serr != nil {
		return "", false
	}
	name := sel.EnvProfile()
	if name == "" || shell.Pinned(shell.OSLookup) || shell.ReadState(shell.OSLookup).Profile == name {
		return "", false
	}
	if _, gerr := s.Profiles.Get(name); gerr == nil || errors.Is(gerr, profile.ErrNotFound) || gerr.Error() != err.Error() {
		return "", false
	}
	return name, true
}

// printable escapes control and format characters (and invalid UTF-8) in
// text that may come from a damaged file, so it cannot drive the terminal or
// forge a line.
func printable(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == utf8.RuneError && !strings.HasPrefix(s[i:], "�"):
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// stillHas says what the calling shell keeps.
func stillHas() string {
	if cur := shell.ReadState(shell.OSLookup).Profile; cur != "" {
		return fmt.Sprintf("this shell still has %q", cur)
	}
	return "this shell has no envmgr profile active"
}

// explain turns a failed activation into the reason shown in parentheses and
// the retry prefix: "Run: " when following again may work as it is (a
// prompt, more time, the server back), "Fix it, then run: " when something
// must change first (a key, the app name, the reference). ok is false only
// for the cmd refusal, which following cannot help and which names its own
// alternative.
func explain(name string, err error, budget time.Duration) (reason, next string, ok bool) {
	var secretsErr *resolve.SecretsError
	isSecrets := errors.As(err, &secretsErr)
	var unavailable *configsrc.Unavailable
	switch {
	case errors.Is(err, shell.ErrCmdSecrets):
		return "", "", false
	case errors.Is(err, selected.ErrResolveOff):
		return "the hook reads no secrets and no config server: " + EnvHookResolve + "=off", "Run: ", true
	case errors.Is(err, stdcontext.Canceled):
		return "interrupted", "Run: ", true
	case errors.Is(err, stdcontext.DeadlineExceeded) || errors.Is(err, secrets.ErrBatchBudget):
		detail := withoutProfile(name, err)
		if isSecrets {
			detail = secretsErr.Err.Error()
		}
		return fmt.Sprintf("gave up after %s: %s", budget, detail), "Run: ", true
	case isSecrets:
		next = "Run: "
		if !secrets.PromptMayHelp(secretsErr.Err) {
			next = "Fix it, then run: "
		}
		return secretsErr.Err.Error(), next, true
	case errors.As(err, &unavailable):
		return withoutProfile(name, err), "Run: ", true
	}
	return withoutProfile(name, err), "Fix it, then run: ", true
}

// withoutProfile is err's text without the leading `profile "name": `, which
// the not-applied message already says.
func withoutProfile(name string, err error) string {
	return strings.TrimPrefix(err.Error(), fmt.Sprintf("profile %q: ", name))
}

func followCommand(k shell.Kind) string {
	return shell.EvalCommand(k, "envmgr follow --shell "+string(k))
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "sync",
		Short: "Print shell code that applies the machine-wide selection (used by the hook)",
		Long: `Print shell code that makes the current shell match the machine-wide
profile selection (tray icon / "envmgr select"). The shell hook installed with
"envmgr hook" runs it when the selection changes; you rarely need it directly.

Prints nothing when nothing must change: the shell is pinned (it ran
"envmgr use" or activated from the TUI) or already has the selected profile,
and that profile has not changed since the shell applied it. A profile that
did change (envmgr set / unset, an edited file) is applied again, pinned or
not, and "envmgr deactivate" still restores the values from before the first
activation. Changes only on a config server or in gopass are not noticed.
Otherwise it prints the same code as "use" without pinning, or the
deactivate code when the selection was cleared or the selected profile no
longer exists. Only code goes to stdout; messages go to stderr.

Secret references are read without ever prompting (a prompt hook must not
wait for a passphrase). When they cannot be read, nothing is printed on
stdout, the shell keeps the profile it had, and stderr says which command
reads them interactively (envmgr follow). cmd never activates a profile with
secret references (see "envmgr use --help").

It never holds up a prompt for long: reading secrets, the config server and
its API key together get a budget (5s by default), and when it runs out, or
on Ctrl-C, sync gives up the same way (nothing on stdout, exit code 1, the
shell keeps what it had). A read still running after 1s prints one line on
stderr. Settings (environment):
  ENVMGR_HOOK_TIMEOUT   the budget, a duration such as 3s (1s to 15s)
  ENVMGR_HOOK_RESOLVE   off: never read secrets or config servers here; a
                        profile that needs them is reported as not applied

Only the environment scope of the selection is followed. When the selection
also asks for the profile's hosts (envmgr select --hosts) and they are not
applied, a one-line hint is printed on stderr once per selection change: the
hosts file is never written here (it needs an elevated shell / sudo).

  bash/zsh:    eval "$(envmgr sync --shell bash)"
  fish:        envmgr sync --shell fish | source
  PowerShell:  envmgr sync --shell powershell | Invoke-Expression`,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return Run(cmd, c.shellName, false)
		},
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
	c.cmd.Flags().StringVar(&c.shellName, "shell", "", shell.FlagUsage)
	_ = c.cmd.RegisterFlagCompletionFunc("shell", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return shell.Names, cobra.ShellCompDirectiveNoFileComp
	})
}

// CreateCommand builds `envmgr sync` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
