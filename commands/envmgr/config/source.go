package config

import (
	gocontext "context"
	"errors"
	"fmt"
	"sync"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/spf13/cobra"
)

// `envmgr config check|detach|accept <profile>`: the commands around a
// profile's config-server source (admin panel phase G, section 4.6).

func (c *commandDefinition) defineSourceCommands() {
	check := &cobra.Command{
		Use:   "check <profile>",
		Short: "Look the API key up and fetch a profile's config-server source once",
		Long: `Look the profile's API key up and fetch its config-server source once (secret
references are not read). The answer primes the offline cache and records
the key state and the result for the admin panel. stdout holds only the
summary; exit 0 on success, 1 otherwise.`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE:          c.check,
	}
	detach := &cobra.Command{
		Use:           "detach <profile>",
		Short:         "Remove a profile's config-server source (its local variables stay)",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE:          c.detach,
	}
	accept := &cobra.Command{
		Use:   "accept <profile>",
		Short: "Review and accept the values your parent chose for a profile it gave a config-server source",
		Long: `A config-server source your parent set fetches only after you reviewed and
accepted the profile's values here (and again after every change your parent
makes to it). The command lists the values (masked), the hosts entries and
the source, and asks; it needs a terminal and has no --yes.`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE:          c.accept,
	}
	for _, sub := range []*cobra.Command{check, detach, accept} {
		helpers.CobraHelper.AddCommandToParent(sub, c.cmd)
	}
}

// check is `envmgr config check <profile>`: one key lookup (bounded by
// $ENVMGR_CONFIG_TIMEOUT) and one fetch through the resolver, which records
// the status (best effort: a busy entry is skipped).
func (c *commandDefinition) check(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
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
	ctx := cmd.Context()
	if ctx == nil {
		ctx = gocontext.Background()
	}
	src := *p.Source
	var mu sync.Mutex // the hooks run in the lookup's goroutine
	keyState := "not looked up"
	setState := func(s string) { mu.Lock(); keyState = s; mu.Unlock() }
	state := func() string { mu.Lock(); defer mu.Unlock(); return keyState }
	r := resolve.ForStore(store, cmd.ErrOrStderr())
	r.KeyScopedContext = func(ctx gocontext.Context, server, app, env string) (string, string, string, error) {
		kctx, cancel := gocontext.WithTimeout(ctx, configsrc.RequestTimeout())
		defer cancel()
		key, from, scope, err := configsrc.FindKeyScopedContext(kctx, server, app, env)
		setState(describeKeyScope(scope, err))
		return key, from, scope, err
	}
	r.AppKeyContext = func(ctx gocontext.Context, server, app, env string) (string, string, error) {
		kctx, cancel := gocontext.WithTimeout(ctx, configsrc.RequestTimeout())
		defer cancel()
		key, from, err := configsrc.FindAppKeyContext(kctx, server, app, env)
		setState(describeKeyScope(configsrc.ScopeApp, err))
		return key, from, err
	}
	remote, err := r.Remote(ctx, p)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: key: %s\n", keyState)
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "profile:   %s\nsource:    %s/%s on %s\nkey:       %s\nremote:    %d variable(s)\nmerged:    %d variable(s)\n",
		name, src.App, src.Env, prompt.Printable(src.Server), state(), len(remote), profileops.MergedCount(remote, p.Vars))
	return nil
}

func describeKeyScope(scope string, err error) string {
	switch {
	case err == nil && scope == configsrc.ScopeEnv:
		return "from $" + configsrc.EnvAPIKey
	case err == nil && scope == configsrc.ScopeServer:
		return "stored (the server-wide key)"
	case err == nil:
		return "stored (for exactly this app/env)"
	case errors.Is(err, configsrc.ErrNoKey):
		return "missing"
	}
	return "could not be read"
}

// detach is `envmgr config detach <profile>`.
func (c *commandDefinition) detach(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	store, err := c.deps.store()
	if err != nil {
		return err
	}
	changed, err := profileops.ClearSource(store, name)
	if errors.Is(err, profile.ErrNotFound) {
		return fmt.Errorf("profile %q not found", name)
	}
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: removed the config-server source of %s; its local variables stay\n", name)
	} else {
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: %s has no config-server source\n", name)
	}
	return nil
}

// accept is `envmgr config accept <profile>` (decision G3-15): the review
// of the parent's values, a question on a terminal (default no, no --yes),
// and the acceptance only while the profile is still what was shown.
func (c *commandDefinition) accept(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	store, err := c.deps.store()
	if err != nil {
		return err
	}
	shown, err := getProfile(store, name)
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	if shown.Source == nil || !shown.SourceFromParent {
		return &profileops.NoParentSourceError{Profile: name}
	}
	if !shown.RemoteWritten {
		fmt.Fprintf(stderr, "envmgr: %s is already accepted\n", name)
		return nil
	}
	if c.deps.terminal == nil || c.deps.discard == nil || c.deps.confirm == nil || !c.deps.terminal() {
		return errors.New("config accept needs a terminal")
	}
	profileops.ReportParentValues(stderr, shown)
	profileops.ParentValuesWarning(stderr)
	fmt.Fprintf(stderr, "envmgr: review the values with `envmgr profile show %s --reveal` first\n", name)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = gocontext.Background()
	}
	if err := c.deps.discard(stderr); err != nil {
		return fmt.Errorf("%s; the question was not asked and nothing was changed", prompt.Printable(err.Error()))
	}
	src := *shown.Source
	yes, err := c.deps.confirm(ctx, stderr, fmt.Sprintf("Let %s fetch from %s with your key for %s/%s?", name, prompt.Printable(src.Server), src.App, src.Env))
	switch {
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		yes = false
	case err != nil:
		return fmt.Errorf("%s; nothing was changed", prompt.Printable(err.Error()))
	}
	if !yes {
		fmt.Fprintln(stderr, "envmgr: not accepted; nothing was changed")
		return nil
	}
	if _, err := profileops.AcceptParentValues(store, name, shown); err != nil {
		if errors.Is(err, profileops.ErrChanged) {
			return fmt.Errorf("%s changed while you reviewed it; run the command again", name)
		}
		return err
	}
	fmt.Fprintf(stderr, "envmgr: accepted; %s fetches on its next activation (asked again after any change your parent makes)\n", name)
	return nil
}
