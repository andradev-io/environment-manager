package parent

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/internal/profile"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// parent profiles <agent>
func createProfilesCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	return newLeaf(parent, "profiles <agent>", "List the profile names on a child", 1,
		func(cmd *cobra.Command, args []string) error {
			res, err := relay(args[0], agent.Job{Op: agent.OpList})
			if err != nil {
				return err
			}
			// The child is untrusted: a name it answers must not reach the
			// terminal as an escape sequence or a forged line.
			for _, n := range res.Profiles {
				fmt.Fprintln(cmd.OutOrStdout(), safeText(n))
			}
			return nil
		})
}

// parent show <agent> <profile> [--reveal]
func createShowCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var reveal bool
	command := newLeaf(parent, "show <agent> <profile>", "Show a child's profile: variables (masked unless --reveal) and hosts entries", 2,
		func(cmd *cobra.Command, args []string) error {
			p, err := fetch(args[0], args[1])
			if err != nil {
				return err
			}
			return agent.WriteProfile(cmd.OutOrStdout(), p, reveal)
		})
	command.Flags().BoolVar(&reveal, "reveal", false, "print the values in clear text")
	return command
}

func fetch(child, name string) (profile.Profile, error) {
	if !profile.ValidName(name) {
		return profile.Profile{}, fmt.Errorf("invalid profile name %q", name)
	}
	res, err := relay(child, agent.Job{Op: agent.OpGet, Args: agent.JobArgs{Profile: name}})
	if err != nil {
		return profile.Profile{}, err
	}
	if res.Profile == nil {
		return profile.Profile{}, errNoProfile
	}
	return childProfile(name, *res.Profile)
}

// childProfile checks a profile answered by a child, which is untrusted: it
// may not bring secret references (or the secrets marker) into this machine.
// Its remoteWritten value is ignored: this machine decides the mark (pull
// always sets it on the copy it stores). So is sourceFromParent (phase G):
// a child's get never carries it, and a hostile child that sent it would
// leave a mark without a source once pull drops the source, which the next
// save refuses.
func childProfile(name string, answered profile.Profile) (profile.Profile, error) {
	p := answered
	p.Name = name
	p.RemoteWritten = false
	p.SourceFromParent = false
	if p.Vars == nil {
		p.Vars = map[string]string{}
	}
	if err := agent.CheckChildProfile(p); err != nil {
		return profile.Profile{}, fmt.Errorf("profile %q from the child: %w", name, err)
	}
	return p, nil
}

// errPushSecrets refuses to push a profile with references: sending only its
// literals would silently deliver a broken profile, and references never
// leave this machine.
func errPushSecrets(name string) error {
	return fmt.Errorf("local profile %q has secret references; it cannot be pushed to a child (references and secrets never leave this machine)", name)
}

// parent push <agent> <profile>
func createPushCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	// Since the fix round (D21) the child keeps its own hosts entries when the
	// pushed profile carries none, and always keeps a config-server source;
	// an older child still replaces the whole profile.
	command := newLeaf(parent, "push <agent> <profile>", "Copy a local profile to the child (variables replaced; the child keeps its hosts entries when the profile has none)", 2,
		func(cmd *cobra.Command, args []string) error {
			store, err := profile.NewStore()
			if err != nil {
				return err
			}
			p, err := store.Get(args[1])
			if err != nil {
				return fmt.Errorf("local profile %q: %w", args[1], err)
			}
			if p.HasSecrets() {
				return errPushSecrets(p.Name)
			}
			if _, err := relay(args[0], agent.Job{Op: agent.OpPut, Args: agent.JobArgs{Profile: p.Name, Vars: p.Vars, Hosts: p.Hosts}}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "pushed %q (%d vars, %d hosts entries) to %s\n", p.Name, len(p.Vars), len(p.Hosts), args[0])
			if len(p.Hosts) > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: the hosts entries are stored in the child's profile only; apply them with \"envmgr parent hosts %s apply-profile %s\" (needs --allow-hosts) or on the child\n", args[0], p.Name)
			}
			return nil
		})
	// The profile is this machine's; the agent is not completed.
	command.ValidArgsFunction = complete.Profile(1, complete.NoFiles)
	return command
}

// parent pull <agent> <profile> [--force]
func createPullCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var force bool
	command := newLeaf(parent, "pull <agent> <profile>", "Copy a child's profile into the local store", 2,
		func(cmd *cobra.Command, args []string) error {
			name := args[1]
			if !profile.ValidName(name) {
				return fmt.Errorf("invalid profile name %q", name)
			}
			store, err := profile.NewStore()
			if err != nil {
				return err
			}
			// Checked before contacting the child so a refusal costs no
			// round trip, and again under the lock right before the write.
			if err := checkPullTarget(store, store.Get, name, force); err != nil {
				return err
			}
			p, err := fetch(args[0], name)
			if err != nil {
				return err
			}
			// The child chose these values: a secret reference added to this
			// copy later is refused until they are reviewed (secrets ref).
			p.RemoteWritten = true
			if p.Source != nil {
				p.Source = nil
				fmt.Fprintf(cmd.ErrOrStderr(), "note: the child's profile %q pulls variables from a config server; that source was not copied (a child must not choose which server this machine contacts); set one locally with \"envmgr profile add %s --from-config <app>/<env>\" if you want it\n", name, name)
			}
			err = store.WithLock(func(l profile.Locked) error {
				if err := checkPullTarget(store, l.Get, name, force); err != nil {
					return err
				}
				return l.Save(p)
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "pulled %q (%d vars, %d hosts entries) from %s\n", p.Name, len(p.Vars), len(p.Hosts), args[0])
			fmt.Fprintf(cmd.ErrOrStderr(), "note: %q is marked as written from another machine: \"envmgr secrets ref\" refuses it until you review its values and pass --accept-parent-values\n", p.Name)
			return nil
		})
	command.Flags().BoolVar(&force, "force", false, "overwrite an existing local profile (never one with secret references, or one that cannot be read)")
	return command
}

// checkPullTarget says whether a pull may write the local profile name. A
// local profile with secret references is never replaced, even with --force:
// the references would be lost and the child's literals would take their
// names. One that cannot be read is refused too, since it might hold
// references.
func checkPullTarget(store *profile.Store, get func(string) (profile.Profile, error), name string, force bool) error {
	existing, err := get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return nil
	}
	howTo := fmt.Sprintf("delete it first (envmgr profile delete %s) or rename its file in %s", name, filepath.Join(store.Dir, "profiles"))
	if err != nil {
		return fmt.Errorf("local profile %q cannot be read (%v); refusing to replace it, even with --force, because it might have secret references: %s", name, err, howTo)
	}
	if existing.HasSecrets() {
		return fmt.Errorf("local profile %q has secret references; refusing to replace it with the child's profile, even with --force (the references would be lost): %s", name, howTo)
	}
	if !force {
		return fmt.Errorf("local profile %q already exists (use --force to overwrite)", name)
	}
	return nil
}

// parent set <agent> <profile> <VAR> <value>
func createSetCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	return newLeaf(parent, "set <agent> <profile> <VAR> <value>", "Set one variable in a child's profile (creates the profile if missing)", 4,
		func(cmd *cobra.Command, args []string) error {
			v := args[3]
			_, err := relay(args[0], agent.Job{Op: agent.OpSet, Args: agent.JobArgs{Profile: args[1], Var: args[2], Value: &v}})
			return err
		})
}

// parent unset <agent> <profile> <VAR>
func createUnsetCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	return newLeaf(parent, "unset <agent> <profile> <VAR>", "Remove one variable from a child's profile", 3,
		func(cmd *cobra.Command, args []string) error {
			_, err := relay(args[0], agent.Job{Op: agent.OpUnset, Args: agent.JobArgs{Profile: args[1], Var: args[2]}})
			return err
		})
}

// parent delete <agent> <profile>
func createDeleteCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	return newLeaf(parent, "delete <agent> <profile>", "Delete a profile on a child", 2,
		func(cmd *cobra.Command, args []string) error {
			_, err := relay(args[0], agent.Job{Op: agent.OpDelete, Args: agent.JobArgs{Profile: args[1]}})
			return err
		})
}
