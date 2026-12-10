package parent

import (
	"errors"
	"fmt"
	"io"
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

// tokenNoAdminText is token create's refusal while no admin exists.
const tokenNoAdminText = "no admin exists yet; create the admin first (envmgr parent admin init, or the panel's setup page)"

// expiryForms says which --expires values are accepted (decision D9).
const expiryForms = "1d to 366d, for example 90d, or a date YYYY-MM-DD valid through that whole day in UTC, at most 366 days ahead"

// parent token create --name ci --scope read [--scope profiles:write] --expires 90d
//
// The token alone goes to stdout, every message to stderr (decision D19):
// TOKEN=$(envmgr parent token create ...) captures it, and discarding stderr
// never loses the only copy.
func createTokenCreateCommand(parent *cobra.Command) {
	var name, expires string
	var scopes []string
	command := newLeaf(parent, "create", "Create an API token (printed once, alone on stdout)", 0,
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
				return fmt.Errorf("--expires is required: %s", expiryForms)
			}
			expAt, err := admin.ParseExpiry(expires)
			if err != nil {
				return err
			}
			dir, err := tokenParentDir()
			if err != nil {
				return err
			}
			// A token is bound to the current admin (phase G): with no admin
			// there is nothing to bind it to, and a pre-G creds file gets its
			// admin id (and the one-time binding of earlier tokens) first.
			if _, err := admin.EnsureAdminID(dir); err != nil {
				if errors.Is(err, admin.ErrCredsNotExist) {
					return errors.New(tokenNoAdminText)
				}
				return fmt.Errorf("could not prepare admin-creds.json (%v); try again", err)
			}
			plain, rec, err := admin.CreateToken(dir, name, scopes, expAt)
			if err != nil {
				return err
			}
			stderr := cmd.ErrOrStderr()
			fmt.Fprintf(stderr, "token %q created (prefix %s, scopes %s, expires %s)\n", rec.Name, safeText(rec.Prefix), safeText(strings.Join(rec.Scopes, ",")), fmtTime(rec.ExpiresAt))
			fmt.Fprintln(stderr, "store this token now; it is shown only once and only its hash is kept:")
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), plain); err != nil {
				// Nobody holds the token, yet it counts against the limit and
				// keeps its name: say how to get rid of it.
				return fmt.Errorf("token %q was created but could not be written to stdout (%w); revoke it with 'envmgr parent token revoke %s' and create it again", rec.Name, err, safeText(rec.Name))
			}
			return nil
		})
	f := command.Flags()
	f.StringVar(&name, "name", "", "token name (required)")
	f.StringArrayVar(&scopes, "scope", nil, "scope to grant, repeatable (required; at least one)")
	f.StringVar(&expires, "expires", "", "expiry (required): "+expiryForms)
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
				return writeJSON(cmd.OutOrStdout(), views)
			}
			return writeTokenTable(cmd.OutOrStdout(), views)
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
}

// writeTokenTable prints the token listing. Names come from tokens.json,
// which the HTTP API writes too, so every text cell goes through safeText.
func writeTokenTable(w io.Writer, views []tokenView) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tPREFIX\tSCOPES\tCREATED\tEXPIRES\tLAST USED")
	for _, v := range views {
		last := "-"
		if v.LastUsedAt != nil {
			last = fmtTime(*v.LastUsedAt)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", safeText(v.Name), safeText(v.Prefix), safeText(strings.Join(v.Scopes, ",")), fmtTime(v.CreatedAt), fmtTime(v.ExpiresAt), last)
	}
	return tw.Flush()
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
