// Package complete holds the shell completion of names (cobra
// ValidArgsFunction and flag completion): profiles, their variables and hosts
// entries, named config servers and whatever a command lists itself.
//
// It only reads local files: no network, no secrets, no values, URLs or keys,
// and it writes nothing. Any error completes nothing, without a message.
package complete

import (
	"regexp"
	"slices"
	"strings"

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

// Names completes the argument at index pos with what list returns; every
// other argument gets nothing. list only reads local files.
func Names(pos int, list func(cmd *cobra.Command, args []string) []string) Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) != pos {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filter(list(cmd, args), nil, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
}

// Var completes a profile name, then the name (never the value) of one of its
// variables or secret references. filesFrom is as in Profile.
func Var(filesFrom int) Func {
	first := Profile(0, filesFrom)
	second := Names(1, func(cmd *cobra.Command, args []string) []string {
		p, ok := get(cmd, args[0])
		if !ok {
			return nil
		}
		var names []string
		for n := range p.Vars {
			names = append(names, n)
		}
		for n := range p.Secrets {
			names = append(names, n)
		}
		slices.Sort(names)
		return names
	})
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		switch {
		case len(args) == 0:
			return first(cmd, args, toComplete)
		case len(args) == 1:
			return second(cmd, args, toComplete)
		}
		return first(cmd, args, toComplete)
	}
}

// HostTarget completes a profile name, then a hostname or IP of its hosts
// entries.
func HostTarget(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return Profile(0, NoFiles)(cmd, args, toComplete)
	}
	return Names(1, func(cmd *cobra.Command, args []string) []string {
		p, ok := get(cmd, args[0])
		if !ok {
			return nil
		}
		var out []string
		for _, h := range p.Hosts {
			out = append(out, h.Names...)
		}
		for _, h := range p.Hosts {
			out = append(out, h.IP)
		}
		return out
	})(cmd, args, toComplete)
}

// SourceTarget completes <app>/<env> with those the local profiles take from a
// config server.
func SourceTarget(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return Names(0, func(cmd *cobra.Command, _ []string) []string {
		var out []string
		for _, n := range profiles(cmd) {
			if p, ok := get(cmd, n); ok && p.Source != nil {
				out = append(out, p.Source.App+"/"+p.Source.Env)
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	})(cmd, args, toComplete)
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

// store is the store of cmd's --home flag when it has one and it is set, else
// the default one.
func store(cmd *cobra.Command) (*profile.Store, error) {
	dir, _ := cmd.Flags().GetString("home")
	if dir == "" {
		var err error
		if dir, err = profile.DefaultDir(); err != nil {
			return nil, err
		}
	}
	return &profile.Store{Dir: dir}, nil
}

func get(cmd *cobra.Command, name string) (profile.Profile, bool) {
	s, err := store(cmd)
	if err != nil {
		return profile.Profile{}, false
	}
	p, err := s.Get(name)
	return p, err == nil
}

func profiles(cmd *cobra.Command) []string {
	s, err := store(cmd)
	if err != nil {
		return nil
	}
	names, err := s.List()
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

// safeWord is what a completion may look like. Some names come from a child
// machine or a file others write, and the shell puts a completion on the
// command line: nothing it would interpret, and nothing read as a flag.
var safeWord = regexp.MustCompile(`^[A-Za-z0-9_.:%/][A-Za-z0-9_.:%/-]*$`)

// filter keeps the names that start with prefix, are not in used and are a
// safeWord.
func filter(names, used []string, prefix string) []string {
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, prefix) && !slices.Contains(used, n) && safeWord.MatchString(n) {
			out = append(out, n)
		}
	}
	return out
}
