package agent

// `envmgr agent allow <cap>` and `envmgr agent deny <cap>`: the child-local
// allowances of admin panel phase E (section 2 of the design note). The
// grant is consent of the person at this machine: allow needs a terminal on
// stdin and stderr, shows what the parent may then do, discards typed-ahead
// input and asks (default no; there is no --yes). It tells the parent first
// and records the allowance only after the parent's 204 (remote.AllowLocalCap).
// deny removes it locally first, needs no question (narrowing is always
// safe) and tells the parent best-effort (remote.DenyLocalCap).
//
// Everything goes to stderr; stdout stays empty. Every field the parent
// supplied (its label, the address, the name it gave this machine, the text
// of an error it answered) is printed through prompt.Printable, so an escape
// sequence in a label cannot rewrite or hide the disclosure.

import (
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/prompt"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/spf13/cobra"
)

// deps is what the agent commands take from the machine; tests replace it.
type deps struct {
	// agentDir is the folder of parent.json (remote.AgentDir).
	agentDir func() (string, error)
	// terminal reports whether stdin and stderr are both terminals.
	terminal func() bool
	// discard throws away input typed ahead of the question; its error
	// matches prompt.ErrStaleInput when that could not be done.
	discard func(w io.Writer) error
	// confirm asks a yes/no question on w (default no).
	confirm func(ctx gocontext.Context, w io.Writer, question string) (bool, error)
}

// discardedNote is printed when typed-ahead input was thrown away.
const discardedNote = "  (what was typed before this question was discarded; answer now)"

func defaultDeps() deps {
	var once sync.Once
	var in *prompt.Reader
	reader := func() *prompt.Reader {
		once.Do(func() { in = prompt.NewReader(os.Stdin) })
		return in
	}
	return deps{
		agentDir: remote.AgentDir,
		terminal: func() bool { return prompt.IsTerminal(os.Stdin) && prompt.IsTerminal(os.Stderr) },
		discard: func(w io.Writer) error {
			n, err := reader().DiscardTypedAhead()
			if err != nil {
				return err
			}
			if n > 0 {
				fmt.Fprintln(w, discardedNote)
			}
			return nil
		},
		confirm: func(ctx gocontext.Context, w io.Writer, question string) (bool, error) {
			p := &prompt.Prompter{In: reader(), Out: w}
			return p.Confirm(ctx, question)
		},
	}
}

// announceTimeout bounds the call that tells the parent (allow, deny).
const announceTimeout = 30 * time.Second

// quoted is s escaped with prompt.Printable, in double quotes: for text the
// parent supplied.
func quoted(s string) string { return `"` + prompt.Printable(s) + `"` }

// localCapArg checks the capability argument of allow and deny: only the
// child-local ones (remote.LocalCaps). The grants a parent gives in an
// invite (hosts, inventory) are not allowed or denied here.
func localCapArg(arg string) (string, error) {
	c := strings.TrimSpace(arg)
	if remote.IsLocalCap(c) {
		return c, nil
	}
	return "", fmt.Errorf("unknown capability %s: only %s can be allowed or denied on this machine (hosts and inventory come with the parent's invite)", quoted(arg), strings.Join(remote.LocalCaps, ", "))
}

func (c *commandDefinition) defineLocalCapCommands() {
	caps := strings.Join(remote.LocalCaps, "|")
	allow := &cobra.Command{
		Use:   "allow <" + caps + ">",
		Short: "Let the parent control this machine's dotfiles (asks first; run it yourself on this machine)",
		Long: `Allow the parent this machine is bound to to control its dotfiles: check the
state of the repository registered with ` + "`envmgr dotfiles`" + `, pull it, show a link plan,
link it (with backups; a shown plan after a TOTP re-check in the parent's panel)
and unlink it. It can never clone or register a repository, choose a path, URL
or branch, or run a command.

envmgr shows what the parent may then do and asks; the answer is no unless you
type y. It needs a terminal on stdin and stderr and has no --yes: only the
person at this machine can give this grant (a parent, its panel or a token
never can). The parent is told first; the allowance is recorded here only
when the parent took it. Undo it with ` + "`envmgr agent deny dotfiles`" + `.
Nothing is written to stdout.`,
		Args:         cobra.ExactArgs(1),
		ValidArgs:    remote.LocalCaps,
		SilenceUsage: true,
		RunE:         c.runAllow,
	}
	deny := &cobra.Command{
		Use:   "deny <" + caps + ">",
		Short: "Take back a grant given with `envmgr agent allow` (removed here first, then the parent is told)",
		Long: `Remove a grant given with ` + "`envmgr agent allow`" + `. The allowance is removed on this
machine first, so the parent's next dotfiles job is refused even when the parent
cannot be reached; then the parent is told (best effort). No question is
asked: taking a grant back is always safe. Nothing is written to stdout.`,
		Args:         cobra.ExactArgs(1),
		ValidArgs:    remote.LocalCaps,
		SilenceUsage: true,
		RunE:         c.runDeny,
	}
	c.cmd.AddCommand(allow, deny)
}

// runAllow is `envmgr agent allow <cap>`: terminal, binding, disclosure,
// typed-ahead discard, question (default no), then remote.AllowLocalCap,
// which tells the parent first and records the allowance only on its 204.
// Nothing is sent or written before the yes.
func (c *commandDefinition) runAllow(cmd *cobra.Command, args []string) error {
	capName, err := localCapArg(args[0])
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	// Fail closed: without a way to check the terminal, discard typed-ahead
	// input and ask, nothing is asked and nothing is sent.
	if c.deps.terminal == nil || c.deps.discard == nil || c.deps.confirm == nil || !c.deps.terminal() {
		return fmt.Errorf("envmgr agent allow needs a terminal on stdin and stderr: run this yourself on this machine. Nothing was sent or changed")
	}
	dir, err := c.deps.agentDir()
	if err != nil {
		return err
	}
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return err
	}
	text, question, ok := disclosure(capName, b)
	if !ok {
		// A capability without a disclosure is never asked for.
		return fmt.Errorf("envmgr cannot describe %s here, so it cannot be allowed; nothing was sent or changed", quoted(capName))
	}
	if al, ok := b.Allowance(capName); ok {
		fmt.Fprintf(stderr, "(%s is already allowed for this parent since %s; allowing it again tells the parent again)\n", capName, al.Since.Local().Format("2006-01-02 15:04"))
	}
	fmt.Fprint(stderr, text)

	base := cmd.Context()
	if base == nil {
		base = gocontext.Background()
	}
	if err := c.deps.discard(stderr); err != nil {
		return fmt.Errorf("%s; the question was not asked and nothing was sent or changed", prompt.Printable(err.Error()))
	}
	yes, err := c.deps.confirm(base, stderr, question)
	switch {
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		yes = false
	case err != nil:
		return fmt.Errorf("%s; nothing was sent or changed", prompt.Printable(err.Error()))
	}
	if !yes {
		fmt.Fprintln(stderr, "Not allowed; nothing was sent or changed.")
		return nil
	}

	actx, cancel := gocontext.WithTimeout(base, announceTimeout)
	defer cancel()
	al, err := remote.AllowLocalCap(actx, dir, b, capName)
	if err != nil {
		return allowError(err)
	}
	fmt.Fprintf(stderr, "Allowed: parent %s may now control the dotfiles of this machine (since %s).\n", quoted(b.Parent), al.Since.Local().Format("2006-01-02 15:04"))
	fmt.Fprintf(stderr, "A running `envmgr agent run` uses it from its next job. Undo it with `envmgr agent deny %s`.\n", capName)
	return nil
}

// allowError is the error of a failed allow: the remote package's own
// errors as they are (their texts are fixed: ErrParentTooOld, ErrRevoked,
// ErrTooManyAllowanceChanges, ErrBindingChanged, ErrBindingBusy, ErrNotBound,
// ErrFingerprintMismatch), anything else (a network error, a text the parent
// answered) escaped. Nothing was recorded on this machine in any of these
// cases.
func allowError(err error) error {
	for _, known := range []error{remote.ErrParentTooOld, remote.ErrRevoked, remote.ErrTooManyAllowanceChanges, remote.ErrBindingChanged, remote.ErrBindingBusy, remote.ErrNotBound, remote.ErrFingerprintMismatch} {
		if errors.Is(err, known) {
			return known
		}
	}
	return fmt.Errorf("could not allow it: %s; the allowance was not recorded on this machine", prompt.Printable(err.Error()))
}

// runDeny is `envmgr agent deny <cap>`: remote.DenyLocalCap removes the
// allowance here first, under the binding lock, then tells the parent best
// effort. A parent that cannot be told is reported, not an error (the
// allowance is gone and the parent drops its copy at the first job this
// machine refuses), except a 401: the parent revoked this machine
// (remote.ErrRevoked), reported after the local removal.
func (c *commandDefinition) runDeny(cmd *cobra.Command, args []string) error {
	capName, err := localCapArg(args[0])
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	dir, err := c.deps.agentDir()
	if err != nil {
		return err
	}
	// Read for the parent's label in the messages only; DenyLocalCap reads
	// the file again under the lock.
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return err
	}
	base := cmd.Context()
	if base == nil {
		base = gocontext.Background()
	}
	dctx, cancel := gocontext.WithTimeout(base, announceTimeout)
	defer cancel()
	res, err := remote.DenyLocalCap(dctx, dir, capName)
	if err != nil {
		if errors.Is(err, remote.ErrBindingBusy) || errors.Is(err, remote.ErrNotBound) {
			return err
		}
		return fmt.Errorf("could not remove the allowance: %s", prompt.Printable(err.Error()))
	}
	if res.Removed {
		fmt.Fprintf(stderr, "Denied: the local %s allowance was removed; parent %s can no longer control the dotfiles of this machine.\n", capName, quoted(b.Parent))
	} else {
		fmt.Fprintf(stderr, "%s was not allowed on this machine; nothing to remove here.\n", capName)
	}
	switch n := res.Notified; {
	case n == nil:
		fmt.Fprintln(stderr, "The parent was told.")
	case errors.Is(n, remote.ErrRevoked):
		return remote.ErrRevoked
	case errors.Is(n, remote.ErrParentTooOld):
		fmt.Fprintln(stderr, "The parent runs an older envmgr, which has no dotfiles control.")
	default:
		fmt.Fprintf(stderr, "Could not tell the parent (%s); it drops its copy of the grant at the first dotfiles job this machine refuses.\n", prompt.Printable(n.Error()))
	}
	return nil
}

// disclosure is what allow shows before it asks for capability c, and the
// question, for binding b. ok is false for a capability without a text,
// which is then never asked for.
func disclosure(c string, b *remote.Binding) (text, question string, ok bool) {
	if c != remote.CapDotfiles {
		return "", "", false
	}
	var s strings.Builder
	fmt.Fprintf(&s, "Parent %s (%s) knows this machine as %s, with role %s.\n\n", quoted(b.Parent), prompt.Printable(b.Addr), quoted(b.Name), prompt.Printable(string(b.Role)))
	s.WriteString(`If you allow dotfiles control, the admin of that parent (in its panel, or with
an API token for everything but link) can, on the dotfiles repository
registered here with ` + "`envmgr dotfiles`" + ` and on nothing else:
  - see the repository's state (branch, commit, upstream, local changes) and
    the names of its entries and where they are linked
  - pull it (fast-forward only, from its configured upstream; refused with
    local changes); in link mode every linked file (~/.bashrc, ~/.ssh/config,
    ...) shows the pulled content as soon as the pull ends
  - show a link plan
  - link it, moving anything in the way aside as a backup (only a plan it was
    shown, after a TOTP re-check in its panel)
  - unlink it, putting backups back (copies and changed files are kept)
It can never clone or register a repository, choose a path, a URL or a
branch, or run a command.
`)
	if b.Role != remote.RoleReadWrite {
		s.WriteString("This parent has the read-only role here: it can only see the state.\n")
	}
	s.WriteString(`Dotfiles jobs are refused while the agent runs as root, elevated or as a
service.
Undo it at any time with ` + "`envmgr agent deny dotfiles`" + ` on this machine, or by
removing the grant in the parent's panel.

`)
	return s.String(), fmt.Sprintf("Allow parent %s to control the dotfiles of this machine?", quoted(b.Parent)), true
}
