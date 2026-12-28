package parent

import (
	"strings"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/internal/admin"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/spf13/cobra"
)

// Shell completion of the parent commands. Everything comes from the hub's own
// files: no child is contacted, so a child's profiles and variable names are
// those of its last inventory. Any error completes nothing.

type lister = func(cmd *cobra.Command, args []string) []string

// addCompletions sets the completion of every parent command that takes a
// name. parent is `envmgr parent`.
func addCompletions(parent *cobra.Command) {
	set := func(path string, f complete.Func) {
		command, rest, err := parent.Find(strings.Fields(path))
		if err == nil && len(rest) == 0 {
			command.ValidArgsFunction = f
		}
	}
	for _, path := range []string{"profiles", "revoke", "inventory"} {
		set(path, positions(agentNames))
	}
	for _, path := range []string{"show", "pull", "delete"} {
		set(path, positions(agentNames, childProfiles))
	}
	for _, path := range []string{"set", "unset"} {
		set(path, positions(agentNames, childProfiles, childVars))
	}
	// push sends a profile of this machine.
	local := complete.Profile(1, complete.NoFiles)
	set("push", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return positions(agentNames)(cmd, args, toComplete)
		}
		return local(cmd, args, toComplete)
	})
	set("hosts", positions(agentNames, fixed("list", "add", "remove", "group", "apply-profile", "unapply"), hostsFirst, hostsSecond))
	set("cancel", positions(inviteNames))
	set("token revoke", positions(tokenNames))
	set("webhook remove", positions(subscriptionIDs))
}

// positions completes each argument with its own lister.
func positions(listers ...lister) complete.Func {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) >= len(listers) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete.Names(len(args), listers[len(args)])(cmd, args, toComplete)
	}
}

func fixed(words ...string) lister {
	return func(*cobra.Command, []string) []string { return words }
}

// hostsFirst follows `hosts <agent> <action>`.
func hostsFirst(cmd *cobra.Command, args []string) []string {
	switch args[1] {
	case "group":
		return []string{"enable", "disable"}
	case "apply-profile":
		return childProfiles(cmd, args)
	}
	return nil
}

// hostsSecond follows `hosts <agent> group enable|disable`.
func hostsSecond(_ *cobra.Command, args []string) []string {
	if args[1] != "group" {
		return nil
	}
	var out []string
	if inv, ok := lastInventory(args[0]); ok && inv.Hosts != nil {
		for _, g := range inv.Hosts.Groups {
			out = append(out, g.Name)
		}
	}
	return out
}

func agentNames(*cobra.Command, []string) []string {
	st, err := hubState()
	if err != nil {
		return nil
	}
	list, err := st.Agents()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range list {
		out = append(out, a.Name)
	}
	return out
}

func inviteNames(*cobra.Command, []string) []string {
	st, err := hubState()
	if err != nil {
		return nil
	}
	list, err := st.Invites()
	if err != nil {
		return nil
	}
	var out []string
	for _, i := range list {
		out = append(out, i.Name)
	}
	return out
}

func lastInventory(child string) (agent.InventoryResult, bool) {
	st, err := hubState()
	if err != nil {
		return agent.InventoryResult{}, false
	}
	all, err := st.LoadInventory()
	if err != nil {
		return agent.InventoryResult{}, false
	}
	inv, ok := all[child]
	return inv, ok
}

// childProfiles lists the profiles of the child args[0].
func childProfiles(_ *cobra.Command, args []string) []string {
	inv, _ := lastInventory(args[0])
	var out []string
	for _, p := range inv.Profiles {
		out = append(out, p.Name)
	}
	return out
}

// childVars lists the variable names of the profile args[1] of the child
// args[0].
func childVars(_ *cobra.Command, args []string) []string {
	inv, _ := lastInventory(args[0])
	for _, p := range inv.Profiles {
		if p.Name == args[1] {
			return p.VarNames
		}
	}
	return nil
}

func tokenNames(*cobra.Command, []string) []string {
	dir, err := tokenParentDir()
	if err != nil {
		return nil
	}
	list, err := admin.ListTokens(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, t := range list {
		out = append(out, t.Name)
	}
	return out
}

func subscriptionIDs(*cobra.Command, []string) []string {
	dir, err := agent.ParentDir()
	if err != nil {
		return nil
	}
	list, err := webhooks.NewStore(dir).ListSubscriptions()
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range list {
		out = append(out, s.ID)
	}
	return out
}
