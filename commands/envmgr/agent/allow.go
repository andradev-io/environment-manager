package agent

// `envmgr agent allow <cap>` and `envmgr agent deny <cap>`: the child-local
// allowances of admin panel phase E (section 2 of the design note). The
// grant is consent of the person at this machine: allow needs a terminal on
// stdin and stderr, shows what the parent may then do, discards typed-ahead
// input and asks (default no; there is no --yes). It tells the parent first
// and records the allowance only after the parent's 204 (remote.AllowLocalCap).
// deny removes it locally first, needs no question (narrowing is always
// safe) and tells the parent best-effort (remote.DenyLocalCap). The packages
// grant of phase F works the same way; `deny packages` then also cancels the
// package requests that wait on this machine (grant_removed), after the
// binding lock is released. The config grant of phase G (config-server
// sources) works the same way; `deny config` leaves the sources a parent
// already set (they are profile content).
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
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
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
		Short: "Let the parent control this machine's dotfiles, ask it for packages, or set its profiles' config-server sources (asks first; run it yourself on this machine)",
		Long: `Give the parent this machine is bound to one of these grants:

  dotfiles   control this machine's dotfiles: check the state of the
             repository registered with ` + "`envmgr dotfiles`" + `, pull it, show a link
             plan, link it (with backups; a shown plan after a TOTP re-check in
             the parent's panel) and unlink it. It can never clone or register
             a repository, choose a path, URL or branch, or run a command.
  packages   ask this machine for packages: list the groups of its package
             file and the built-in catalog, ask for groups or catalog
             packages, and see the plan summary this machine computes and the
             result. Nothing is installed until you approve the request here
             with ` + "`envmgr packages pending approve`" + `, which shows every command
             first. It can never choose a command, manager, package file,
             catalog, repository, path or URL, or see command lines.
  config     set and remove the config-server sources of this machine's
             profiles. A source the parent sets fetches nothing until you
             accept the profile with ` + "`envmgr config accept <profile>`" + ` and store
             an API key for exactly its server, app and env with
             ` + "`envmgr config login --profile <profile>`" + `. It can never receive,
             send or store an API key, or receive a value from the config
             server.

envmgr shows what the parent may then do and asks; the answer is no unless you
type y. It needs a terminal on stdin and stderr and has no --yes: only the
person at this machine can give a grant (a parent, its panel or a token never
can). The parent is told first; the allowance is recorded here only when the
parent took it. Undo it with ` + "`envmgr agent deny dotfiles`" + `,
` + "`envmgr agent deny packages`" + ` or ` + "`envmgr agent deny config`" + `. Nothing is written to stdout.`,
		Args:         cobra.ExactArgs(1),
		ValidArgs:    remote.LocalCaps,
		SilenceUsage: true,
		RunE:         c.runAllow,
	}
	deny := &cobra.Command{
		Use:   "deny <" + caps + ">",
		Short: "Take back a grant given with `envmgr agent allow` (removed here first, then the parent is told)",
		Long: `Remove a grant given with ` + "`envmgr agent allow`" + `. The allowance is removed on this
machine first, so the parent's next dotfiles job (deny dotfiles) or package
request (deny packages) or config-server source change (deny config) is refused
even when the parent cannot be reached; then the parent is told (best effort).
deny packages then cancels the package requests that wait here (an install
already running is not stopped: Ctrl-C in its terminal does that). deny config
leaves the sources the parent already set; remove them with
` + "`envmgr config detach <profile>`" + `. No question is asked: taking a grant back is always
safe. Nothing is written to stdout.`,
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

	if capName == remote.CapPackages {
		if err := cancelLeftovers(stderr, dir, b.Credential); err != nil {
			return err
		}
	}
	actx, cancel := gocontext.WithTimeout(base, announceTimeout)
	defer cancel()
	al, err := remote.AllowLocalCap(actx, dir, b, capName)
	if err != nil {
		return allowError(capName, err)
	}
	since := al.Since.Local().Format("2006-01-02 15:04")
	switch capName {
	case remote.CapPackages:
		fmt.Fprintf(stderr, "Allowed: parent %s may now ask this machine for packages (since %s). Nothing is installed until you approve a request here with `envmgr packages pending approve`.\n", quoted(b.Parent), since)
	case remote.CapConfig:
		fmt.Fprintf(stderr, "Allowed: parent %s may now set and remove the config-server sources of this machine's profiles (since %s). A source it sets fetches nothing until you accept the profile with `envmgr config accept <profile>` and store a key for exactly its app/env.\n", quoted(b.Parent), since)
	default:
		fmt.Fprintf(stderr, "Allowed: parent %s may now control the dotfiles of this machine (since %s).\n", quoted(b.Parent), since)
	}
	fmt.Fprintf(stderr, "A running `envmgr agent run` uses it from its next job. Undo it with `envmgr agent deny %s`.\n", capName)
	return nil
}

// allowError is the error of a failed allow of capability c: the remote
// package's own errors as they are (their texts are fixed: ErrParentTooOld,
// ErrRevoked, ErrTooManyAllowanceChanges, ErrBindingChanged, ErrBindingBusy,
// ErrNotBound, ErrFingerprintMismatch), anything else (a network error, a
// text the parent answered) escaped. A parent of phase E knows
// /v1/agent/caps but not the packages grant and answers 400 to it, and a
// parent of phase F answers 400 to the config grant: that is an older parent
// too, for every grant but dotfiles (the first one /v1/agent/caps took, so a
// 400 to it is a real refusal). Nothing was recorded on this machine in any of these
// cases.
func allowError(c string, err error) error {
	for _, known := range []error{remote.ErrParentTooOld, remote.ErrRevoked, remote.ErrTooManyAllowanceChanges, remote.ErrBindingChanged, remote.ErrBindingBusy, remote.ErrNotBound, remote.ErrFingerprintMismatch} {
		if errors.Is(err, known) {
			return known
		}
	}
	var ae *remote.APIError
	if c != remote.CapDotfiles && errors.As(err, &ae) && ae.Status == http.StatusBadRequest {
		return remote.ErrParentTooOld
	}
	return fmt.Errorf("could not allow it: %s; the allowance was not recorded on this machine", prompt.Printable(err.Error()))
}

// capWhat is what the parent may do with capability c, for the deny lines:
// "control the dotfiles of this machine", "ask this machine for packages" or
// "set or remove the config-server sources of this machine's profiles".
func capWhat(c string) string {
	switch c {
	case remote.CapPackages:
		return "ask this machine for packages"
	case remote.CapConfig:
		return "set or remove the config-server sources of this machine's profiles"
	}
	return "control the dotfiles of this machine"
}

// capJob names one job of capability c: "dotfiles job", "package request" or
// "config-server source change".
func capJob(c string) string {
	switch c {
	case remote.CapPackages:
		return "package request"
	case remote.CapConfig:
		return "config-server source change"
	}
	return "dotfiles job"
}

// capFeature names capability c's feature at the parent: "dotfiles control",
// "package requests" or "config-server sources".
func capFeature(c string) string {
	switch c {
	case remote.CapPackages:
		return "package requests"
	case remote.CapConfig:
		return "config-server sources"
	}
	return "dotfiles control"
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
		fmt.Fprintf(stderr, "Denied: the local %s allowance was removed; parent %s can no longer %s.\n", capName, quoted(b.Parent), capWhat(capName))
	} else {
		fmt.Fprintf(stderr, "%s was not allowed on this machine; nothing to remove here.\n", capName)
	}
	if capName == remote.CapConfig {
		// Nothing to cancel: config jobs do not wait on this machine.
		fmt.Fprintln(stderr, "Sources it already set stay until you remove them with `envmgr config detach <profile>`.")
	}
	// The binding lock is released (DenyLocalCap): the package requests that
	// wait here are cancelled under the store lock, never both held.
	var cancelErr error
	if capName == remote.CapPackages {
		cancelErr = cancelPackageRequests(stderr, dir)
	}
	switch n := res.Notified; {
	case n == nil:
		fmt.Fprintln(stderr, "The parent was told.")
	case errors.Is(n, remote.ErrRevoked):
		if cancelErr != nil {
			// Both are said: the revocation, and the requests that could
			// not be cancelled.
			return errors.Join(remote.ErrRevoked, cancelErr)
		}
		return remote.ErrRevoked
	case errors.Is(n, remote.ErrParentTooOld):
		fmt.Fprintf(stderr, "The parent runs an older envmgr, which has no %s.\n", capFeature(capName))
	default:
		fmt.Fprintf(stderr, "Could not tell the parent (%s); it drops its copy of the grant at the first %s this machine refuses.\n", prompt.Printable(n.Error()), capJob(capName))
	}
	return cancelErr
}

// cancelPackageRequests is the second half of `envmgr agent deny packages`:
// every package request that waits here (planning or awaiting approval) is
// cancelled with reason grant_removed (pkgrequest.Store.CancelOpen), and it
// says how many. An install already running is never stopped from here. A
// store that cannot be changed is an error after the allowance is gone: the
// requests cannot be approved without it, and they expire within a day.
func cancelPackageRequests(w io.Writer, dir string) error {
	st := remote.PackagesStore(dir)
	n, err := st.CancelOpen(pkgrequest.ReasonGrantRemoved)
	if err != nil {
		return fmt.Errorf("the packages allowance was removed, but the waiting package requests could not be cancelled (%s); none of them can be approved without the allowance, and each expires within 24 hours", prompt.Printable(err.Error()))
	}
	switch n {
	case 0:
		fmt.Fprintln(w, "No package request was waiting on this machine.")
	case 1:
		fmt.Fprintln(w, "Cancelled 1 waiting package request (grant_removed).")
	default:
		fmt.Fprintf(w, "Cancelled %d waiting package requests (grant_removed).\n", n)
	}
	if recs, err := st.List(); err == nil {
		for _, r := range recs {
			if r.State == pkgrequest.StateRunning {
				fmt.Fprintln(w, "A package install approved on this machine is still running; it is not stopped (Ctrl-C in its terminal stops it).")
				break
			}
		}
	}
	return nil
}

// cancelLeftovers cancels the package requests that still wait here although
// the packages allowance is gone (the deny that removed it could not change
// the store), before allow gives it back: a request once denied must not become
// approvable again. While the allowance is there nothing is touched. A store
// that cannot be changed refuses the allow.
func cancelLeftovers(w io.Writer, dir, credential string) error {
	if had, err := remote.AllowedNow(dir, credential, remote.CapPackages); err == nil && had {
		return nil
	}
	n, err := remote.PackagesStore(dir).CancelOpen(pkgrequest.ReasonGrantRemoved)
	if err != nil {
		return fmt.Errorf("package requests from before may still wait here and could not be cancelled (%s); nothing was sent or changed, try again", prompt.Printable(err.Error()))
	}
	if n > 0 {
		fmt.Fprintf(w, "Cancelled %d package request(s) left from before the allowance was removed (grant_removed).\n", n)
	}
	return nil
}

// disclosure is what allow shows before it asks for capability c, and the
// question, for binding b. ok is false for a capability without a text,
// which is then never asked for.
func disclosure(c string, b *remote.Binding) (text, question string, ok bool) {
	switch c {
	case remote.CapDotfiles:
		return dotfilesDisclosure(b)
	case remote.CapPackages:
		return packagesDisclosure(b)
	case remote.CapConfig:
		return configDisclosure(b)
	}
	return "", "", false
}

// configDisclosure is what allow shows before it asks for the config grant
// (phase G, section 4.4): what the parent may then do, what follows for a
// source it sets, what it can never do through envmgr, what it already could
// (the trust a parent that writes profiles has), and how to undo it.
func configDisclosure(b *remote.Binding) (text, question string, ok bool) {
	var s strings.Builder
	s.WriteString(bindingLine(b))
	s.WriteString(`If you allow config-server sources, the admin of that parent (in its panel;
setting a source needs a TOTP re-check there, removing one an API token
can do) can:
  - point any profile on this machine at a config server (an https URL, or
    plain http only to the loopback address 127.x.x.x or [::1] written as
    numbers), choose its app and env, and create a profile for it
  - replace a source it set, and remove any profile's source (local
    overrides stay); with remove or delete it can also put its own source
    where yours was
What follows for a source the parent set:
  - it is used only with an API key you stored on this machine for exactly
    that server, app and env with
    ` + "`envmgr config login <app>/<env> --server <url>`" + ` (or
    ` + "`envmgr config login --profile <profile>`" + `), never with
    $ENVMGR_CONFIG_API_KEY, never with a server-wide key
  - and only after you accepted the profile's values with
    ` + "`envmgr config accept <profile>`" + ` (asked again after every change the
    parent makes to it)
  - without both nothing is fetched and activation fails with a message;
    nothing is fetched when the parent sets a source
  - once both hold, every activation of the profile here fetches, including
    the prompt hook, ` + "`envmgr follow`" + ` and the tray when the profile is the
    machine-wide selection
What it can never do through envmgr: receive, send or store an API key, or
receive a value from the config server (it sees variable names, key state
and error codes).
What it already could, and still can: a parent that may write profiles can
set a variable that your shell runs (such as PROMPT_COMMAND or BASH_ENV); in a
shell that activates such a profile that variable runs commands as you, which
can read the values in that shell and the API keys stored on this machine. It
can also set TLS and proxy settings for that shell (SSL_CERT_FILE,
SSL_CERT_DIR, HTTPS_PROXY) which, with a hosts entry the parent may write, let
it read what envmgr sends from that shell. The rules above protect envmgr's
own fetch, not a shell running the parent's commands or using the parent's
settings: allow this only for a parent you trust with your shell.
`)
	if b.Role != remote.RoleReadWrite {
		s.WriteString("This parent has the read-only role here: it can set or remove no source.\n")
	}
	s.WriteString(`Undo it at any time with ` + "`envmgr agent deny config`" + ` on this machine, or by
removing the grant in the parent's panel; sources already set stay until
removed with ` + "`envmgr config detach <profile>`" + ` or the panel.

`)
	return s.String(), fmt.Sprintf("Allow parent %s to set and remove the config-server sources of this machine's profiles?", quoted(b.Parent)), true
}

// bindingLine names the parent, its address, this machine's name there and
// the role, all escaped.
func bindingLine(b *remote.Binding) string {
	return fmt.Sprintf("Parent %s (%s) knows this machine as %s, with role %s.\n\n", quoted(b.Parent), prompt.Printable(b.Addr), quoted(b.Name), prompt.Printable(string(b.Role)))
}

// packagesDisclosure is what allow shows before it asks for the packages
// grant (phase F, section 2): what the parent may then do, what it never can,
// and how to undo it.
func packagesDisclosure(b *remote.Binding) (text, question string, ok bool) {
	var s strings.Builder
	s.WriteString(bindingLine(b))
	s.WriteString(`If you allow package requests, the admin of that parent (in its panel; an API
token can only draft a request, which the admin must send with a TOTP code)
can:
  - list the groups of this machine's package file and the names of envmgr's
    built-in package catalog
  - ask for groups of that file or for built-in catalog packages
  - see a summary of the plan this machine computes for a request (package
    names, managers, package ids, whether a step needs sudo or administrator)
    and the results
It can never install anything without someone approving it here in a
terminal (` + "`envmgr packages pending approve`" + ` shows every command first), choose
commands, managers, package files, catalogs, repositories, paths or URLs, or
see command lines.
`)
	if b.Role != remote.RoleReadWrite {
		s.WriteString("This parent has the read-only role here: it can only list the groups and catalog packages, not ask for any.\n")
	}
	s.WriteString(`Package requests are refused while the agent runs as root, elevated or as a
service.
Undo it at any time with ` + "`envmgr agent deny packages`" + ` on this machine, or by
removing the grant in the parent's panel; the requests that wait here are
then cancelled.

`)
	return s.String(), fmt.Sprintf("Allow parent %s to ask this machine for packages?", quoted(b.Parent)), true
}

// dotfilesDisclosure is what allow shows before it asks for the dotfiles
// grant (phase E).
func dotfilesDisclosure(b *remote.Binding) (text, question string, ok bool) {
	var s strings.Builder
	s.WriteString(bindingLine(b))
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
