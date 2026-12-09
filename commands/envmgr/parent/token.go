package parent

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// tokenParentDir returns the hub state dir the token store lives in.
func tokenParentDir() (string, error) {
	return agent.ParentDir()
}

// createTokenCommand builds `envmgr parent token` (create, list, revoke).
func createTokenCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	command := newGroup(parent, "token", "Manage admin panel API tokens")
	createTokenCreateCommand(command)
	createTokenListCommand(command)
	createTokenRevokeCommand(command)
	return command
}

// tokenScopes lists the scopes in the order of the design note, for messages.
const tokenScopes = "read, profiles:write, hosts:write, dotfiles:write, packages:request, webhooks:admin"

// parent token create --name ci --scope read [--scope profiles:write] --expires 90d
func createTokenCreateCommand(parent *cobra.Command) {
	var name, expires string
	var scopes []string
	command := newLeaf(parent, "create", "Create an API token (the plaintext is shown once)", 0,
		func(cmd *cobra.Command, args []string) error {
			if name == "" {
				return fmt.Errorf("--name is required")
			}
			if len(scopes) == 0 {
				return fmt.Errorf("at least one --scope is required (valid: %s)", tokenScopes)
			}
			// Name the scope that is wrong; the store only says "invalid scopes".
			for _, s := range scopes {
				if !admin.ValidScopes[s] {
					return fmt.Errorf("unknown --scope %q (valid: %s)", s, tokenScopes)
				}
			}
			if expires == "" {
				return fmt.Errorf("--expires is required (30d, 90d, 365d or an ISO date)")
			}
			expAt, err := admin.ParseExpiry(expires)
			if err != nil {
				return err
			}
			dir, err := tokenParentDir()
			if err != nil {
				return err
			}
			plain, rec, err := admin.CreateToken(dir, name, scopes, expAt)
			if err != nil {
				return err
			}
			stderr := cmd.ErrOrStderr()
			fmt.Fprintln(stderr, "store this token now; it is shown only once and only its hash is kept:")
			fmt.Fprintln(stderr, plain)
			fmt.Fprintf(stderr, "token %q created (prefix %s, scopes %s, expires %s)\n", rec.Name, rec.Prefix, strings.Join(rec.Scopes, ","), fmtTime(rec.ExpiresAt))
			return nil
		})
	f := command.Flags()
	f.StringVar(&name, "name", "", "token name (required)")
	f.StringArrayVar(&scopes, "scope", nil, "scope to grant, repeatable (required; at least one)")
	f.StringVar(&expires, "expires", "", "expiry: 30d, 90d, 365d or an ISO date (required)")
}

// tokenView is the listing form of a token: the hash and the plaintext are
// never part of it. Prefix is the stored start of the token (the same value
// the panel shows), enough to tell two tokens apart and no more.
type tokenView struct {
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

func tokenViews(recs []admin.TokenRecord) []tokenView {
	out := make([]tokenView, 0, len(recs))
	for _, r := range recs {
		out = append(out, tokenView{Name: r.Name, Prefix: r.Prefix, Scopes: r.Scopes,
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, LastUsedAt: r.LastUsedAt})
	}
	return out
}

// parent token list [--json]
func createTokenListCommand(parent *cobra.Command) {
	var jsonOut bool
	command := newLeaf(parent, "list", "List active API tokens (never the token itself)", 0,
		func(cmd *cobra.Command, args []string) error {
			dir, err := tokenParentDir()
			if err != nil {
				return err
			}
			recs, err := admin.ListTokens(dir)
			if err != nil {
				return err
			}
			views := tokenViews(recs)
			if jsonOut {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(views)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tPREFIX\tSCOPES\tCREATED\tEXPIRES\tLAST USED")
			for _, v := range views {
				last := "-"
				if v.LastUsedAt != nil {
					last = fmtTime(*v.LastUsedAt)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", v.Name, v.Prefix, strings.Join(v.Scopes, ","), fmtTime(v.CreatedAt), fmtTime(v.ExpiresAt), last)
			}
			return tw.Flush()
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
}

// parent token revoke <name>
func createTokenRevokeCommand(parent *cobra.Command) {
	newLeaf(parent, "revoke <name>", "Revoke an API token by name", 1,
		func(cmd *cobra.Command, args []string) error {
			dir, err := tokenParentDir()
			if err != nil {
				return err
			}
			if err := admin.RevokeToken(dir, args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "revoked token %q; anything still using it stops working on its next request\n", args[0])
			return nil
		})
}
