package parent

import (
	"errors"
	"fmt"
	"text/tabwriter"

	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// parent inventory <agent> [--json]
func createInventoryCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var jsonOut bool
	command := newLeaf(parent, "inventory <agent>", "Show the configuration inventory of a child machine", 1,
		func(cmd *cobra.Command, args []string) error {
			child := args[0]

			// Try the running hub's admin API first for stored inventory.
			var inv agent.InventoryResult
			var haveStored bool
			if c, err := adminClient(); err == nil {
				if stored, err := c.Inventory(child); err == nil {
					inv = stored
					haveStored = true
				}
			}

			// If no stored inventory, attempt a live relay.
			if !haveStored {
				res, err := relay(child, agent.Job{Op: agent.OpInventory})
				if err != nil {
					if errors.Is(err, agent.ErrHubNotRunning) {
						return fmt.Errorf("the parent hub is not running; start it with `envmgr parent serve`")
					}
					return err
				}
				// After a successful relay the hub stores the inventory;
				// re-fetch from the admin API.
				if c, cerr := adminClient(); cerr == nil {
					if stored, serr := c.Inventory(child); serr == nil {
						inv = stored
						haveStored = true
					}
				}
				if !haveStored {
					if res.Code == agent.CodeUnknownOperation {
						fmt.Fprintf(cmd.ErrOrStderr(), "agent %q runs an older envmgr version; run 'envmgr update' on that machine to enable inventory\n", child)
						return nil
					}
					if !res.OK {
						return fmt.Errorf("%s: %s", child, safeLine(res.Error))
					}
					return fmt.Errorf("%s: inventory collected but not yet available from the hub", child)
				}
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
