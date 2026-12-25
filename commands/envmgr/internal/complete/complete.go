// Package complete holds the shell completion of names (cobra
// ValidArgsFunction and flag completion): profiles and named config servers.
//
// It only reads local files: no network, no secrets, no values, URLs or keys,
// and it writes nothing. Any error completes nothing, without a message.
package complete

import (
	"slices"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/spf13/cobra"
)

// Func is the signature cobra wants for arguments and flag values.
type Func = func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)

// NoFiles is the Profile filesFrom of a command none of whose arguments is a
// file.
const NoFiles = -1

// Profile completes a profile name as the argument at index pos. The arguments
// from index filesFrom on get the shell's file completion (NoFiles: none does);
// every other argument gets nothing.
func Profile(pos, filesFrom int) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if filesFrom != NoFiles && len(args) >= filesFrom {
			return nil, cobra.ShellCompDirectiveDefault
		}
		if len(args) != pos {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filter(profiles(cmd), nil, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
}

// Profiles completes any number of profile names, leaving out those already
// given.
func Profiles(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return filter(profiles(cmd), args, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// Server completes the name of a config server as the only argument.
func Server(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return ServerFlagValue(cmd, args, toComplete)
}

// ServerFlagValue completes the value of a --server flag with the server names
// (a URL is accepted there too, and is never offered).
func ServerFlagValue(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return filter(servers(), nil, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// ServerFlag registers ServerFlagValue for the --server flag of cmd.
func ServerFlag(cmd *cobra.Command) {
	_ = cmd.RegisterFlagCompletionFunc("server", ServerFlagValue)
}

// profiles lists the store of cmd's --home flag when it has one and it is set,
// else the default one.
func profiles(cmd *cobra.Command) []string {
	dir, _ := cmd.Flags().GetString("home")
	if dir == "" {
		var err error
		if dir, err = profile.DefaultDir(); err != nil {
			return nil
		}
	}
	names, err := (&profile.Store{Dir: dir}).List()
	if err != nil {
		return nil
	}
	return names
}

func servers() []string {
	dir, err := profile.DefaultDir()
	if err != nil {
		return nil
	}
	list, err := configsrc.LoadServers(dir)
	if err != nil {
		return nil
	}
	return list.Names()
}

// filter keeps the names that start with prefix, are not in used and hold no
// control character (a completion is written to the terminal).
func filter(names, used []string, prefix string) []string {
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, prefix) && !slices.Contains(used, n) && strings.IndexFunc(n, unicode.IsControl) < 0 {
			out = append(out, n)
		}
	}
	return out
}
