package config

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/spf13/cobra"
)

// loadServers reads the named servers of the envmgr home dir.
func loadServers() (string, configsrc.Servers, error) {
	dir, err := profile.DefaultDir()
	if err != nil {
		return "", configsrc.Servers{}, err
	}
	list, err := configsrc.LoadServers(dir)
	return dir, list, err
}

func unknownServer(name string) error {
	return fmt.Errorf("no config server named %q; see \"envmgr config server list\"", name)
}

// accessLabel is what the prompt file shows too: text from a hand-edited file
// is never printed as it is.
func accessLabel(access string) string {
	if access == configsrc.AccessRead {
		return configsrc.AccessRead
	}
	return "write"
}

// overriding names the variable that wins over the current server in this
// shell, or "".
func overriding() string {
	for _, v := range []string{configsrc.EnvServerName, configsrc.EnvServer} {
		if os.Getenv(v) != "" {
			return "$" + v
		}
	}
	return ""
}

func noteOverride(cmd *cobra.Command) {
	if v := overriding(); v != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: %s is set and overrides the current server in this shell\n", v)
	}
}

func serverAdd(cmd *cobra.Command, name, rawURL string, force bool) error {
	cmd.SilenceUsage = true
	if !configsrc.ValidServerName(name) {
		return fmt.Errorf("invalid server name %q: use letters, digits, - and _ (at most 64, starting with a letter or digit)", name)
	}
	if rawURL == "" {
		return errors.New("pass the server address with --url <https://host>")
	}
	url, err := configsrc.NormalizeServer(rawURL)
	if err != nil {
		return err
	}
	dir, list, err := loadServers()
	if err != nil {
		return err
	}
	if old, ok := list.Servers[name]; ok && !force {
		return fmt.Errorf("config server %q already exists (%s); pass --force to replace it", name, old.URL)
	}
	first := len(list.Servers) == 0
	if first {
		list.Current = name
	}
	list.Servers[name] = configsrc.NamedServer{URL: url, Access: configsrc.AccessRead}
	if err := list.Save(dir); err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "envmgr: config server %q saved (%s)\n", name, url)
	if first {
		fmt.Fprintf(stderr, "envmgr: %q is now the current config server\n", name)
		noteOverride(cmd)
	}
	return nil
}

func serverList(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true
	_, list, err := loadServers()
	if err != nil {
		return err
	}
	if len(list.Servers) == 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), "envmgr: no config servers; add one with \"envmgr config server add <name> --url <https://host>\"")
		return nil
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	for _, name := range list.Names() {
		mark := " "
		if name == list.Current {
			mark = "*"
		}
		s := list.Servers[name]
		fmt.Fprintf(w, "%s %s\t%s\t%s\n", mark, name, accessLabel(s.Access), s.URL)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	noteOverride(cmd)
	return nil
}

func serverUse(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
	dir, list, err := loadServers()
	if err != nil {
		return err
	}
	s, ok := list.Servers[name]
	if !ok {
		return unknownServer(name)
	}
	list.Current = name
	if err := list.Save(dir); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: %q is now the current config server (%s)\n", name, s.URL)
	noteOverride(cmd)
	return nil
}

func serverRemove(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
	dir, list, err := loadServers()
	if err != nil {
		return err
	}
	s, ok := list.Servers[name]
	if !ok {
		return unknownServer(name)
	}
	delete(list.Servers, name)
	wasCurrent := list.Current == name
	if wasCurrent {
		list.Current = ""
	}
	if err := list.Save(dir); err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "envmgr: config server %q removed\n", name)
	if wasCurrent {
		fmt.Fprintln(stderr, "envmgr: it was the current server; choose another with \"envmgr config server use <name>\"")
	}
	fmt.Fprintf(stderr, "envmgr: its API keys were not deleted: remove them with \"envmgr config logout <app>/<env> --server %s\"\n", s.URL)
	return nil
}

func serverCurrent(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true
	dir, err := profile.DefaultDir()
	if err != nil {
		return err
	}
	url, name, from, err := configsrc.ResolveServer(dir, "")
	if err != nil {
		return err
	}
	access := configsrc.AccessRead
	label := url
	if name != "" {
		list, err := configsrc.LoadServers(dir)
		if err != nil {
			return err
		}
		access = accessLabel(list.Servers[name].Access)
		label = name + "  " + url
	}
	if overriding() != "" {
		from += " overrides the current server"
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  (%s)\n", label, access, from)
	return nil
}

// serverCommand is "envmgr config server": the named config servers.
func (c *commandDefinition) serverCommand() *cobra.Command {
	server := &cobra.Command{
		Use:   "server",
		Short: "Name the config servers and choose the current one",
		Long: `Give config servers a name and choose the current one, which commands use when
--server is not passed. A command picks its server in this order: --server (a
name or a URL), $ENVMGR_CONFIG_SERVER (this shell only), $ENVMGR_CONFIG_URL,
the current server.

A profile stores the URL of its server, not the name: changing the current
server or a name's URL does not change existing profiles. Naming a server does
not make $ENVMGR_CONFIG_API_KEY go to it: that still takes $ENVMGR_CONFIG_URL
or $ENVMGR_CONFIG_TRUSTED_SERVERS.`,
		Example: "  envmgr config server add demo --url https://config.demo.andradev.io\n  envmgr config server use demo\n  envmgr config server list",
		Args:    cobra.NoArgs,
		Run:     c.showHelp,
	}

	var url string
	var force bool
	add := &cobra.Command{
		Use:           "add <name> --url <https://host>",
		Short:         "Save a config server under a name (the first one becomes current)",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return serverAdd(cmd, args[0], url, force)
		},
	}
	add.Flags().StringVar(&url, "url", "", "config server base URL (https only, except localhost)")
	add.Flags().BoolVar(&force, "force", false, "replace a server that already has this name")

	list := &cobra.Command{
		Use:           "list",
		Short:         "List the named config servers (* marks the current one)",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE:          serverList,
	}
	use := &cobra.Command{
		Use:               "use <name>",
		ValidArgsFunction: complete.Server,
		Short:             "Make a named config server the current one",
		Args:              cobra.ExactArgs(1),
		SilenceErrors:     true,
		RunE:              serverUse,
	}
	remove := &cobra.Command{
		Use:               "remove <name>",
		ValidArgsFunction: complete.Server,
		Short:             "Forget a named config server (its API keys are kept)",
		Args:              cobra.ExactArgs(1),
		SilenceErrors:     true,
		RunE:              serverRemove,
	}
	current := &cobra.Command{
		Use:           "current",
		Short:         "Show the config server commands use here, and where it comes from",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE:          serverCurrent,
	}
	for _, sub := range []*cobra.Command{add, list, use, remove, current} {
		helpers.CobraHelper.AddCommandToParent(sub, server)
	}
	return server
}
