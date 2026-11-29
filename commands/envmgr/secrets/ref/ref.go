// Package ref implements `envmgr secrets ref`: point a profile variable at a
// gopass secret. It never reads the secret.
package ref

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
	envcontext "github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *envcontext.EnvContext
	parentCommand *cobra.Command
	field         string
	// acceptParentValues accepts the values of a profile written from
	// another machine (see profile.RemoteWrittenError).
	acceptParentValues bool
}

// previous is what the variable was before the reference was saved: the
// literals and references of the same name in any case.
type previous struct {
	literals []string
	refs     []namedRef
}

type namedRef struct {
	name string
	ref  profile.SecretRef
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name, key, path := args[0], args[1], args[2]
	if err := checkNames(name, key); err != nil {
		return err
	}
	if cmd.Flags().Changed("field") && c.field == "" {
		return errors.New("--field was given an empty name; omit --field to read the password (the first line)")
	}
	ref := profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: c.field}
	if err := ref.Validate(); err != nil {
		return fmt.Errorf("invalid reference: %w", err)
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	res, err := saveReference(store, name, key, ref, c.acceptParentValues)
	if res.remote != nil {
		reportRemoteValues(stderr, *res.remote)
	}
	if errors.Is(err, profile.ErrRemoteWritten) {
		return refuseRemote(stderr, name, err)
	}
	if err != nil {
		return err
	}
	reportReplaced(stderr, name, key, res.was)
	fmt.Fprintf(stderr, "envmgr: %s in profile %q now reads %s at activation (the value is never stored)\n", key, name, describe(ref))
	if res.remote != nil {
		fmt.Fprintf(stderr, "envmgr: accepted the values above; profile %q is now treated as a local profile (a parent can no longer read or change it: it has a secret reference)\n", name)
	}
	warnIfNotListed(cmd.Context(), stderr, ref.Path)
	if os.Getenv(shell.EnvProfile) == name {
		fmt.Fprintf(stderr, "envmgr: profile %q is active; run \"envmgr use %s\" again to apply\n", name, name)
	}
	return nil
}

func checkNames(name, key string) error {
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q (letters, digits, '_', '.', '-'; must start with a letter or digit)", name)
	}
	if !profile.ValidVar(key) {
		return fmt.Errorf("invalid variable name %q (letters, digits and '_'; must not start with a digit)", key)
	}
	if shell.Reserved(key) {
		return fmt.Errorf("variable %q uses the reserved ENVMGR_ prefix", key)
	}
	return nil
}

// saved is what saveReference saw under the lock: what key was before, and
// the profile as it was when it is marked as written from another machine.
type saved struct {
	was    previous
	remote *profile.Profile
}

// saveReference stores ref for key (creating the profile when missing). The
// check of the RemoteWritten mark, what key was before and the write all
// happen under one store lock. A marked profile is refused
// (profile.ErrRemoteWritten, nothing saved) unless accept is set.
func saveReference(store *profile.Store, name, key string, ref profile.SecretRef, accept bool) (saved, error) {
	var res saved
	err := store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		if err != nil && !errors.Is(err, profile.ErrNotFound) {
			return err
		}
		res.was = previousOf(p, key)
		if p.RemoteWritten {
			cp := p
			res.remote = &cp
		}
		if accept {
			return l.SetSecretAccepted(name, key, ref)
		}
		return l.SetSecret(name, key, ref)
	})
	return res, err
}

func previousOf(p profile.Profile, key string) previous {
	literals, refs := p.SameVariable(key)
	was := previous{literals: literals}
	for _, k := range refs {
		was.refs = append(was.refs, namedRef{name: k, ref: p.Secrets[k]})
	}
	return was
}

// reportRemoteValues lists what in p was chosen on another machine:
// variable names (values masked), hosts entries in full and the config
// server, if any.
func reportRemoteValues(w io.Writer, p profile.Profile) {
	fmt.Fprintf(w, "envmgr: profile %q was written from another machine (by a parent of this machine, or pulled from a child with \"envmgr parent pull\"), so these values were chosen there:\n", p.Name)
	var vars, hostsOut bytes.Buffer
	_ = profile.Write(&vars, p, false, profile.SectionVars)
	_ = profile.Write(&hostsOut, p, false, profile.SectionHosts)
	writeIndented(w, "variables (values masked)", vars.String())
	writeIndented(w, "hosts entries", hostsOut.String())
	if p.Source == nil {
		fmt.Fprintln(w, "envmgr:   config server: none")
		return
	}
	fmt.Fprintf(w, "envmgr:   config server: pulls variables from %s (%s/%s) at activation\n", p.Source.Server, p.Source.App, p.Source.Env)
}

func writeIndented(w io.Writer, title, lines string) {
	if lines == "" {
		fmt.Fprintf(w, "envmgr:   %s: none\n", title)
		return
	}
	fmt.Fprintf(w, "envmgr:   %s:\n", title)
	for _, l := range strings.Split(strings.TrimRight(lines, "\n"), "\n") {
		fmt.Fprintf(w, "envmgr:     %s\n", l)
	}
}

// refuseRemote explains a refusal of a profile marked as written from
// another machine; nothing was saved.
func refuseRemote(w io.Writer, name string, err error) error {
	fmt.Fprintln(w, "envmgr: a variable such as a proxy (HTTPS_PROXY, HTTP_PROXY), a URL, PATH or NODE_OPTIONS, or a hosts entry, can send the secret to another machine.")
	fmt.Fprintf(w, "envmgr: review the values with \"envmgr profile show %s --reveal\", then run the same command again with --accept-parent-values to keep them and add the reference\n", name)
	return fmt.Errorf("nothing was saved: %w", err)
}

func reportReplaced(w io.Writer, name, key string, was previous) {
	for _, k := range was.literals {
		reportReplacedLiteral(w, name, key, k)
	}
	for _, r := range was.refs {
		reportReplacedRef(w, name, key, r)
	}
}

func reportReplacedLiteral(w io.Writer, name, key, old string) {
	if old == key {
		fmt.Fprintf(w, "envmgr: %s in profile %q had a literal value; replaced it with the reference\n", key, name)
		return
	}
	fmt.Fprintf(w, "envmgr: removed the literal %s from profile %q; the reference %s replaces it (names differing only by case are one variable)\n", old, name, key)
}

func reportReplacedRef(w io.Writer, name, key string, old namedRef) {
	if old.name == key {
		fmt.Fprintf(w, "envmgr: %s in profile %q pointed to %s; replaced that reference\n", key, name, describe(old.ref))
		return
	}
	fmt.Fprintf(w, "envmgr: removed the reference %s (to %s) from profile %q; the reference %s replaces it (names differing only by case are one variable)\n", old.name, describe(old.ref), name, key)
}

// warnIfNotListed checks the path against `gopass ls --flat` (never
// decrypting, never prompting, from the environment without the active
// profile). The reference is already saved either way: the store may be
// synced later.
func warnIfNotListed(ctx context.Context, w io.Writer, path string) {
	opts := secrets.Options{Mode: secrets.NeverPrompt, Env: shell.CleanEnviron(os.Environ())}
	missing, err := secrets.NewGopass().Missing(ctx, []string{path}, opts)
	switch {
	case errors.Is(err, secrets.ErrNotInstalled):
		fmt.Fprintf(w, "envmgr: gopass was not found in PATH, so %q could not be checked; saved anyway\n", path)
	case err != nil:
		fmt.Fprintf(w, "envmgr: could not check %q in gopass (%v); saved anyway\n", path, err)
	case len(missing) > 0:
		fmt.Fprintf(w, "envmgr: warning: gopass has no secret at %q (see `gopass ls`)%s; saved anyway, in case the store is synced later\n", path, slashHint(path))
	}
}

// slashHint points out a Windows-style separator: gopass paths use "/".
func slashHint(path string) string {
	if !strings.Contains(path, `\`) {
		return ""
	}
	return `; gopass paths use "/" between folders, not "\"`
}

// describe names a reference for this command's messages with the path (and
// field) quoted like every other line of the command, e.g.
// gopass "work/db/dev" field "username".
func describe(r profile.SecretRef) string {
	if r.Field == "" {
		return fmt.Sprintf("%s %q", r.Provider, r.Path)
	}
	return fmt.Sprintf("%s %q field %q", r.Provider, r.Path, r.Field)
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "ref <profile> <VAR> <path> [--field name] [--accept-parent-values]",
		Short: "Point a profile variable at a gopass secret (creates the profile if missing)",
		Long: `Make VAR in a profile take its value from the gopass secret at path, read
each time the profile is activated ("envmgr use", "envmgr run", the hook). The
profile file stores only the reference; the value is never written to disk.

envmgr only reads secrets: create and edit them with gopass (gopass insert,
gopass edit). This command never reads the secret. When gopass is available
it checks that path is listed by "gopass ls --flat" and warns (but still
saves) when it is not; when gopass is missing or the listing fails, it saves
and says the path could not be checked.

Without --field the password (the first line, "gopass show -o") is read.
--field <name> reads one field of the secret instead; "--field password"
means a field named "password", not the first line.

A variable is a literal or a reference, never both: a literal or reference of
the same name, also one differing only by case, is replaced (and stderr names
it). "envmgr set" over a reference replaces it the other way; "envmgr unset" removes a reference. The profile is created
when it does not exist. Variable names follow the "envmgr set" rules
(no ENVMGR_ prefix). An empty --field "" is refused.

A profile written from another machine (by a parent of this machine with
"parent push/set/unset", or copied here with "envmgr parent pull") is
refused: its values were chosen there, and a variable such as HTTPS_PROXY, a
URL, PATH or NODE_OPTIONS, or a hosts entry, can send the secret elsewhere.
The command then saves nothing, lists the profile's variable names (values
masked), hosts entries and config server, and exits non-zero. Review the
values with "envmgr profile show <profile> --reveal" and run the command
again with --accept-parent-values: the reference is saved and the profile
counts as local from then on (a parent can no longer read or change it). On
other profiles the flag changes nothing.

  envmgr secrets ref dev API_KEY work/api/dev
  envmgr secrets ref dev DB_USER work/db/dev --field username
  envmgr secrets ref dev API_KEY work/api/dev --accept-parent-values`,
		Args:          cobra.ExactArgs(3),
		SilenceErrors: true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineFlags() {
	c.cmd.Flags().StringVar(&c.field, "field", "", "read this field of the secret (default: the password, i.e. the first line)")
	c.cmd.Flags().BoolVar(&c.acceptParentValues, "accept-parent-values", false, "add the reference to a profile written from another machine (by a parent, or pulled from a child) after reviewing its values; it then counts as a local profile")
}

// CreateCommand builds `envmgr secrets ref` and attaches it to parentCommand.
func CreateCommand(context *envcontext.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
