package parent

import (
	"errors"
	"fmt"
	"text/tabwriter"

	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// inventoryClient is what `parent inventory` asks the running hub: the copy
// it stored and a live relay to the child. *agent.AdminClient is one; tests
// use a fake.
type inventoryClient interface {
	Inventory(agent string) (agent.InventoryResult, error)
	Relay(agent string, job agent.Job) (agent.Result, error)
}

// newInventoryClient connects to the running hub's admin API. Tests replace
// it.
var newInventoryClient = func() (inventoryClient, error) {
	c, err := adminClient()
	if err != nil {
		return nil, err
	}
	return c, nil
}

// errOlderChild means the child answered the live request with
// unknown_operation: its envmgr predates the inventory operation.
var errOlderChild = errors.New("the child does not know the inventory operation")

// parent inventory <agent> [--json]
func createInventoryCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var jsonOut bool
	command := newLeaf(parent, "inventory <agent>", "Show the configuration inventory of a child machine", 1,
		func(cmd *cobra.Command, args []string) error {
			child := args[0]
			inv, live, err := fetchInventory(child)
			if errors.Is(err, errOlderChild) {
				// Informational, not a failure: nothing is wrong on either side.
				fmt.Fprintf(cmd.ErrOrStderr(), "agent %q runs an older envmgr version; run 'envmgr update' on that machine to enable inventory\n", child)
				return nil
			}
			if err != nil {
				return err
			}
			if live {
				// On stderr in both modes, so --json keeps stdout pure JSON
				// and still tells a live answer from a stored copy.
				fmt.Fprintf(cmd.ErrOrStderr(), "the hub has no stored inventory for %q yet (it stores only what the child uploads); this is the child's live answer\n", child)
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), inv)
			}
			writeInventoryTable(cmd, child, inv)
			return nil
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
	return command
}

// fetchInventory returns the inventory the running hub stored for child or,
// when it has none, the child's live answer: the hub relays that answer but
// does not store it (it keeps only the child's own uploads), so asking it
// again would find nothing. live reports that the answer is the live one.
func fetchInventory(child string) (inv agent.InventoryResult, live bool, err error) {
	c, err := newInventoryClient()
	if err != nil {
		return inv, false, hubDown(err)
	}
	if stored, err := c.Inventory(child); err == nil {
		return stored, false, nil
	}
	res, err := c.Relay(child, agent.Job{Op: agent.OpInventory})
	if err != nil {
		if errors.Is(err, agent.ErrHubNotRunning) {
			return inv, false, hubDown(err)
		}
		return inv, false, fmt.Errorf("%s: %w", child, err)
	}
	inv, err = liveInventory(child, res)
	return inv, err == nil, err
}

// liveInventory takes the inventory out of a child's answer to the inventory
// operation. The child is untrusted: its error text goes through safeLine,
// and the inventory itself is only ever printed through safeText or
// writeJSON.
func liveInventory(child string, res agent.Result) (agent.InventoryResult, error) {
	switch {
	case !res.OK && res.Code == agent.CodeUnknownOperation:
		return agent.InventoryResult{}, errOlderChild
	case !res.OK:
		return agent.InventoryResult{}, fmt.Errorf("%s: %s", child, safeLine(res.Error))
	case res.Inventory == nil:
		return agent.InventoryResult{}, fmt.Errorf("%s: the child answered without an inventory", child)
	}
	return *res.Inventory, nil
}

// hubDown says how to start the hub when err is ErrHubNotRunning; any other
// error is returned as it is.
func hubDown(err error) error {
	if errors.Is(err, agent.ErrHubNotRunning) {
		return errors.New("the parent hub is not running; start it with `envmgr parent serve`")
	}
	return err
}

// writeInventoryTable prints a child's inventory. The child wrote every
// string in it and is untrusted, so each one goes through safeText.
func writeInventoryTable(cmd *cobra.Command, child string, inv agent.InventoryResult) {
	stderr := cmd.ErrOrStderr()
	out := cmd.OutOrStdout()

	fmt.Fprintf(stderr, "inventory for %q (collected %s)\n\n", child, fmtTime(inv.CollectedAt))

	// System section
	s := inv.System
	fmt.Fprintln(out, "SYSTEM")
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "  OS\t%s\n", safeText(s.OS))
	fmt.Fprintf(tw, "  Arch\t%s\n", safeText(s.Arch))
	if s.DistroID != "" {
		distro := s.DistroID
		if s.DistroVer != "" {
			distro += " " + s.DistroVer
		}
		fmt.Fprintf(tw, "  Distro\t%s\n", safeText(distro))
	}
	if s.WSL {
		fmt.Fprintln(tw, "  WSL\tyes")
	}
	fmt.Fprintf(tw, "  Hostname\t%s\n", safeText(s.Hostname))
	fmt.Fprintf(tw, "  envmgr\t%s\n", safeText(s.EnvmgrVer))
	if s.SelectedProfile != "" {
		fmt.Fprintf(tw, "  Selected profile\t%s\n", safeText(s.SelectedProfile))
	}
	tw.Flush()

	// Shells
	if len(s.Shells) > 0 {
		fmt.Fprintln(out, "\nSHELLS")
		tw = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		for _, sh := range s.Shells {
			hook := "-"
			if sh.HookInstalled {
				hook = "installed"
			}
			fmt.Fprintf(tw, "  %s\t%s\thook: %s\n", safeText(sh.Kind), safeText(sh.Path), hook)
		}
		tw.Flush()
	}

	// Profiles
	fmt.Fprintln(out, "\nPROFILES")
	if len(inv.Profiles) == 0 {
		fmt.Fprintln(out, "  (none)")
	} else {
		tw = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  NAME\tVARS\tHOSTS ENTRIES\tREMOTE\tSECRETS")
		for _, p := range inv.Profiles {
			remote := "-"
			if p.RemoteWritten {
				remote = "yes"
			}
			secrets := "-"
			if p.HasReferences {
				secrets = "yes"
			}
			fmt.Fprintf(tw, "  %s\t%d\t%d\t%s\t%s\n", safeText(p.Name), len(p.VarNames), p.HostsEntryCount, remote, secrets)
		}
		tw.Flush()
	}

	// Hosts
	if inv.Hosts != nil {
		fmt.Fprintln(out, "\nHOSTS")
		if inv.Hosts.AppliedProfile != "" {
			fmt.Fprintf(out, "  Applied profile: %s\n", safeText(inv.Hosts.AppliedProfile))
		} else {
			fmt.Fprintln(out, "  Applied profile: (none)")
		}
		if inv.Hosts.HasManagedBlock {
			fmt.Fprintf(out, "  Managed block: present (%d groups)\n", inv.Hosts.GroupCount)
		} else {
			fmt.Fprintln(out, "  Managed block: (empty)")
		}
	}

	// Dotfiles
	if inv.Dotfiles != nil {
		fmt.Fprintln(out, "\nDOTFILES")
		d := inv.Dotfiles
		if d.Registered {
			fmt.Fprintf(out, "  Registered: yes\n")
			fmt.Fprintf(out, "  Links: %d ok, %d broken\n", d.LinksOK, d.LinksBroken)
		} else {
			fmt.Fprintln(out, "  (not configured)")
		}
	}

	// Packages
	if inv.Packages != nil {
		fmt.Fprintln(out, "\nPACKAGES")
		if inv.Packages.PackageFileExists {
			fmt.Fprintln(out, "  Package file: present")
		} else {
			fmt.Fprintln(out, "  (no package file)")
		}
	}

	fmt.Fprintf(stderr, "\nhash: %s\n", safeText(inv.Hash))
}
