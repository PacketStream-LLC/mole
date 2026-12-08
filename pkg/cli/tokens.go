package cli

// Agent tokens for the "local" auth provider: one per agent, so each is revocable on
// its own. Like the `users` commands these open the tower database directly, so an
// agent can be provisioned before any API credential exists.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/spf13/cobra"
)

func newTokensCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tokens",
		Short: "Manage agent tokens (local auth provider only)",
		Long: "Manage the long-lived tokens servers authenticate with. Clients do " +
			"not need one: they sign in as a user with `mole login`.",
	}
	cmd.AddCommand(newTokensAddCmd(), newTokensListCmd(), newTokensRevokeCmd())
	return cmd
}

func newTokensAddCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
		owner    string
		user     string
		label    string
		value    string
		admin    bool
	)
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Mint an agent token and print it",
		Long: "Mint a long-lived agent token. Use --admin for a server: registering " +
			"a server requires admin, and admin is what grants it reach across owners.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if value != "" {
				if owner == "" && !admin {
					return fmt.Errorf("an owner is required for a non-admin token")
				}
				if err := local.SeedToken(db, value, owner, user, admin); err != nil {
					return err
				}
				fmt.Fprintln(out, "token is in place")
				return nil
			}
			value, tok, err := local.CreateToken(db, owner, user, label, admin)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "created token id=%d owner=%s admin=%t\n", tok.ID, tok.OwnerID, tok.Admin)
			fmt.Fprintf(out, "%s\n", value)
			fmt.Fprintln(cmd.ErrOrStderr(), "Store it now: the value is not recoverable.")
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	cmd.Flags().StringVar(&owner, "owner", "", "owner id the token acts as (required unless --admin)")
	cmd.Flags().StringVar(&user, "user", "", "user id recorded on the token")
	cmd.Flags().StringVar(&label, "label", "", "operator-facing note, e.g. the agent name")
	cmd.Flags().StringVar(&value, "value", "", "store this value instead of minting one, for provisioning scripts; an existing token with it is left as it is")
	cmd.Flags().BoolVar(&admin, "admin", false, "make it an admin credential (required to register a server)")
	return cmd
}

func newTokensListCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List agent tokens (values are never shown)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			tokens, err := local.ListTokens(db)
			if err != nil {
				return err
			}
			if len(tokens) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no agent tokens; create one with 'tokens add'")
				return nil
			}
			var b strings.Builder
			for _, tok := range tokens {
				role := "agent"
				if tok.Admin {
					role = "admin"
				}
				fmt.Fprintf(&b, "%d\t%s\t%s\t%s\n", tok.ID, role, tok.OwnerID, tok.Label)
			}
			fmt.Fprint(cmd.OutOrStdout(), b.String())
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	return cmd
}

func newTokensRevokeCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
	)
	cmd := &cobra.Command{
		Use:     "revoke <id>",
		Short:   "Revoke an agent token by its id (from 'tokens list')",
		Args:    cobra.ExactArgs(1),
		Aliases: []string{"rm"},
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseUint(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("token id must be a number (see 'tokens list'): %w", err)
			}
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			if err := local.RevokeToken(db, uint(id)); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "revoked token %d\n", id)
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	return cmd
}
