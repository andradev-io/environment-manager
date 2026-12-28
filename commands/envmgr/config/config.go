// Package config holds "envmgr config": the named config servers and the API
// keys used to pull profiles from them, the check of the profiles that use
// them (status) and the commands around a profile's source (detach, accept).
package config

import (
	"bufio"
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// deps is what the config commands take from the machine; tests replace it.
type deps struct {
	// store opens the profile store (profile.NewStore).
	store func() (*profile.Store, error)
	// readKey reads the API key (hidden input or one stdin line).
	readKey func(cmd *cobra.Command) (string, error)
	// save stores a key and writes its login record (profileops.SaveAPIKey).
	save func(server, app, env, key string) error
	// terminal reports whether stdin and stderr are both terminals (accept).
	terminal func() bool
	// discard throws away input typed ahead of the accept question.
	discard func(w io.Writer) error
	// confirm asks a yes/no question on w (default no).
	confirm func(ctx gocontext.Context, w io.Writer, question string) (bool, error)
	// now is the clock of the status records.
	now func() time.Time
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
		store:    profile.NewStore,
		readKey:  readKey,
		save:     profileops.SaveAPIKey,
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
		now: time.Now,
	}
}

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	server        string
	allEnvs       bool
	profile       string
	statusJSON    bool
	deps          deps
}

func (c *commandDefinition) showHelp(cmd *cobra.Command, args []string) {
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr config"})
}

// target resolves the <app>/<env> argument (empty with --server-wide).
func (c *commandDefinition) target(args []string) (server, app, env string, err error) {
	dir, err := profile.DefaultDir()
	if err != nil {
		return "", "", "", err
	}
	server, _, _, err = configsrc.ResolveServer(dir, c.server)
	if err != nil {
		return "", "", "", err
	}
	if c.allEnvs {
		if len(args) != 0 {
			return "", "", "", errors.New("--server-wide takes no <app>/<env>")
		}
		return server, "", "", nil
	}
	if len(args) != 1 {
		return "", "", "", errors.New("expected <app>/<env> (or --server-wide)")
	}
	app, env, err = configsrc.ParseTarget(args[0])
	return server, app, env, err
}

// readKey reads the API key: hidden input on a terminal (prompt.SecretReader:
// echo restored on every way out, Ctrl-C included; refused where echo cannot
// be turned off, such as mintty and Git Bash), one line from stdin otherwise.
func readKey(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && prompt.IsTerminal(f) {
		sr := prompt.NewSecretReader(prompt.NewReader(f), cmd.ErrOrStderr())
		key, err := sr.ReadSecret(cmd.Context(), "API key")
		switch {
		case errors.Is(err, prompt.ErrCannotHide):
			return "", fmt.Errorf("cannot read the API key here: %w; or set $%s instead", err, configsrc.EnvAPIKey)
		case errors.Is(err, prompt.ErrInterrupted):
			return "", exitcode.New(exitcode.Interrupted, errors.New("interrupted; nothing was saved"))
		case err != nil:
			return "", err
		}
		return strings.TrimSpace(key), nil
	}
	line, err := bufio.NewReader(io.LimitReader(in, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (c *commandDefinition) login(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	if c.profile != "" {
		return c.loginProfile(cmd, args)
	}
	server, app, env, err := c.target(args)
	if err != nil {
		return err
	}
	key, err := c.deps.readKey(cmd)
	if err != nil {
		return err
	}
	if err := c.deps.save(server, app, env, key); err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "envmgr: API key for %s saved in the OS credential store\n", describe(server, app, env))
	c.parentNotice(stderr, server, app, env)
	return nil
}

// loginProfile is `config login --profile <name>` (decision G3-17, security
// review S3): the target comes from the profile, which is shown before the
// key is read and checked again before and after the key is stored. No lock
// is held while the key is read or stored (a credential-store write can wait
// on an unlock dialog).
func (c *commandDefinition) loginProfile(cmd *cobra.Command, args []string) error {
	if len(args) != 0 || cmd.Flags().Changed("server") || c.allEnvs {
		return errors.New("--profile takes the target from the profile; give no target, --server or --server-wide")
	}
	name := c.profile
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	store, err := c.deps.store()
	if err != nil {
		return err
	}
	p, err := getProfile(store, name)
	if err != nil {
		return err
	}
	if p.Source == nil {
		return fmt.Errorf("%s has no config-server source", name)
	}
	shown, fromParent := *p.Source, p.SourceFromParent
	stderr := cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "envmgr: storing a key for %s/%s on %s (profile %s)\n", shown.App, shown.Env, prompt.Printable(shown.Server), name)
	if fromParent {
		fmt.Fprintf(stderr, "envmgr: the source of %s was set by your parent; make sure you trust that server\n", name)
	}
	key, err := c.deps.readKey(cmd)
	if err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return profileops.ErrEmptyKey
	}
	same := func(cur profile.Profile) bool {
		return cur.Source != nil && *cur.Source == shown && cur.SourceFromParent == fromParent
	}
	// Checked again under the store lock (read only), released before the
	// store is written.
	if err := store.WithLock(func(l profile.Locked) error {
		cur, err := l.Get(name)
		if err != nil || !same(cur) {
			return errSourceChanged
		}
		return nil
	}); err != nil {
		if errors.Is(err, errSourceChanged) {
			return fmt.Errorf("the source of %s changed while you typed the key; nothing was stored; run the command again", name)
		}
		return err
	}
	if err := c.deps.save(shown.Server, shown.App, shown.Env, key); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "envmgr: API key for %s saved in the OS credential store\n", describe(shown.Server, shown.App, shown.Env))
	if cur, err := store.Get(name); err != nil || !same(cur) {
		return fmt.Errorf("the source of %s changed while the key was being stored; the key is stored for %s/%s on the server shown above, which this profile no longer uses; remove it with `envmgr config logout` for that account if you do not need it", name, shown.App, shown.Env)
	}
	c.parentNotice(stderr, shown.Server, shown.App, shown.Env)
	return nil
}

var errSourceChanged = errors.New("the source changed")

// parentNotice tells the person which parent-set sources use exactly the
// account a key was just stored for (no question: the key was typed on
// purpose).
func (c *commandDefinition) parentNotice(w io.Writer, server, app, env string) {
	if app == "" && env == "" {
		return // a parent-set source never uses a server-wide key
	}
	store, err := c.deps.store()
	if err != nil {
		return
	}
	names, err := store.List()
	if err != nil {
		return
	}
	want := profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}
	for _, name := range names {
		p, err := store.Get(name)
		if err != nil || !p.SourceFromParent || p.Source == nil || *p.Source != want {
			continue
		}
		if p.RemoteWritten {
			fmt.Fprintf(w, "envmgr: note: the source of profile %s was set by your parent and will use this key once you run `envmgr config accept %s`; make sure you trust its server\n", name, name)
		} else {
			fmt.Fprintf(w, "envmgr: note: the source of profile %s was set by your parent and will now use this key; make sure you trust its server\n", name)
		}
	}
}

func (c *commandDefinition) logout(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	server, app, env, err := c.target(args)
	if err != nil {
		return err
	}
	if err := configsrc.DeleteKey(server, app, env); err != nil {
		return err
	}
	home, err := profile.DefaultDir()
	if err == nil {
		err = configsrc.ClearLogin(home, server, app, env, c.deps.now(), 2*time.Second)
	}
	if err != nil {
		return errors.New("the key is removed, but envmgr could not record it; run `envmgr config logout` again")
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: API key for %s removed from the OS credential store\n", describe(server, app, env))
	return nil
}

func describe(server, app, env string) string {
	server = prompt.Printable(server)
	if app == "" {
		return server + " (all apps)"
	}
	return server + " " + app + "/" + env
}

// getProfile reads name, wording a missing profile.
func getProfile(store *profile.Store, name string) (profile.Profile, error) {
	p, err := store.Get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return p, fmt.Errorf("profile %q not found", name)
	}
	return p, err
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "config",
		Short: "Manage the config servers, API keys and sources of pulled profiles, and check those profiles",
		Long: `Manage the config servers and the API keys used by profiles created with
"envmgr profile add <name> --from-config <app>/<env>". Keys live in the OS
credential store (Windows Credential Manager, macOS Keychain, Linux Secret
Service), never in a profile or in the dotfiles repo; $ENVMGR_CONFIG_API_KEY
overrides the store (CI, containers). "envmgr config status" checks the
profiles that use them.

"envmgr config server" gives servers a name. --server takes a name or a URL;
without it the server is $ENVMGR_CONFIG_SERVER, then $ENVMGR_CONFIG_URL, then
the current server ("envmgr config server use <name>").

A source your parent set (admin panel) uses only a key stored for exactly its
server, app and env ("envmgr config login --profile <name>"), never
$ENVMGR_CONFIG_API_KEY or a server-wide key, and only after you accepted the
profile's values ("envmgr config accept <name>").`,
		Example: "  envmgr config server add demo --url https://config.demo.andradev.io\n  envmgr config login billing-service/dev --server demo\n  envmgr config status",
		Args:    cobra.NoArgs,
		Run:     c.showHelp,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	login := &cobra.Command{
		Use:   "login <app>/<env> | --profile <name>",
		Short: "Store the API key for an app/env (read from a hidden prompt or stdin)",
		Long: `Store the API key for <app>/<env> in the OS credential store. The key is read
from a hidden prompt, or from one line of stdin when piped (never from a flag,
which would end up in the shell history). A read-only key is enough.

With --profile <name> the target is the profile's own source: its server,
app and env are shown before the key is read, and nothing is stored when the
source changes meanwhile.`,
		Example:       "  envmgr config login billing-service/dev --server demo\n  envmgr config login billing-service/dev --server https://config.demo.andradev.io\n  envmgr config login --profile dev",
		SilenceErrors: true,
		RunE:          c.login,
	}
	logout := &cobra.Command{
		ValidArgsFunction: complete.SourceTarget,
		Use:               "logout <app>/<env>",
		Short:             "Remove the stored API key for an app/env",
		SilenceErrors:     true,
		RunE:              c.logout,
	}
	for _, sub := range []*cobra.Command{login, logout} {
		sub.Flags().StringVar(&c.server, "server", "", "config server name or URL (default: $"+configsrc.EnvServerName+", $"+configsrc.EnvServer+", then the current server)")
		sub.Flags().BoolVar(&c.allEnvs, "server-wide", false, "one key for every app/env on the server (instead of <app>/<env>)")
		helpers.CobraHelper.AddCommandToParent(sub, c.cmd)
		complete.ServerFlag(sub)
	}
	login.Flags().StringVar(&c.profile, "profile", "", "store the key for the source of this profile")
	_ = login.RegisterFlagCompletionFunc("profile", complete.Profile(0, complete.NoFiles))
	c.defineSourceCommands()
	status := &cobra.Command{
		Use:               "status [profile]",
		ValidArgsFunction: complete.Profile(0, complete.NoFiles),
		Short:             "Check the config-server profiles: key, server, variables, cache (never values or keys)",
		Long: `Check a profile with a config-server source, or every such profile when none
is named. For each one it reports where the API key comes from (the OS
credential store, $ENVMGR_CONFIG_API_KEY for a trusted server, or the env key
withheld because the server is not $ENVMGR_CONFIG_URL or listed in
$ENVMGR_CONFIG_TRUSTED_SERVERS), whether the server answers and with which HTTP
status, whether the key is accepted, how many variables it sends, the names it
sends that are skipped (invalid, reserved ENVMGR_ or unsafe such as PATH), and
the age of the offline cache.

It makes one request per profile (none when there is no key to send), with the
usual rules: https only (plain http for localhost), no redirects,
$ENVMGR_CONFIG_TIMEOUT. The key lookup is the one an activation makes: a
source your parent set (admin panel) is checked only once you accepted it
("envmgr config accept <profile>") and only with a key stored for exactly its
app/env. The offline cache is not updated; the key state and the result are
recorded in envmgr's status files (what the admin panel shows for this
machine). Values and keys are never printed.

Exit code 0 when every profile checked is OK, 1 otherwise. --json prints a
machine-readable report with the same fields.`,
		Example:       "  envmgr config status\n  envmgr config status dev --json",
		Args:          cobra.MaximumNArgs(1),
		SilenceErrors: true,
		RunE:          c.status,
	}
	status.Flags().BoolVar(&c.statusJSON, "json", false, "print the report as JSON")
	helpers.CobraHelper.AddCommandToParent(status, c.cmd)
	helpers.CobraHelper.AddCommandToParent(c.serverCommand(), c.cmd)
	helpers.CobraHelper.AddCommandToParent(c.getCommand(), c.cmd)
}

func (c *commandDefinition) defineFlags() {}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	return createWith(context, parentCommand, defaultDeps())
}

func createWith(context *context.EnvContext, parentCommand *cobra.Command, d deps) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
		deps:          d,
	}
	return command.createCommandDefinition()
}
