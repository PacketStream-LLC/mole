package cli

// User administration for the "local" auth provider.
//
// These commands operate directly on the tower's database rather than over the API,
// so an operator can create the first account before any credential exists. That is
// also why they are only meaningful for the local provider: a deployment backed by an
// external identity service has no passwords for mole to manage.

import (
	"fmt"
	"os"
	"strings"

	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gorm.io/gorm"
)

func newUsersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "users",
		Short: "Manage local accounts (local auth provider only)",
		Long: "Manage the accounts used by the \"local\" auth provider. These commands " +
			"open the tower database directly, so they work before any credential exists.",
	}
	cmd.AddCommand(newUsersAddCmd(), newUsersPasswordCmd(), newUsersListCmd(),
		newUsersDeleteCmd(), newUsersAdminCmd())
	return cmd
}

// openTowerDB resolves the tower config the same way `tower` does and opens its
// database, so these commands always act on the database the tower actually uses.
func openTowerDB(cfgPath, database string) (*gorm.DB, error) {
	cfg := config.DefaultTower()
	if err := config.LoadRole(cfgPath, config.TowerConfigPaths(), &cfg); err != nil {
		return nil, err
	}
	if database != "" {
		cfg.Database = database
	}
	return local.OpenDB(cfg.Database)
}

// readPassword takes the password from a flag, an environment variable, or an
// interactive prompt. The prompt is preferred because a password passed as an
// argument is visible in the process list and shell history.
func readPassword(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if env := os.Getenv("MOLE_USER_PASSWORD"); env != "" {
		return env, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("no password supplied: use --password, MOLE_USER_PASSWORD, or run interactively")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	first, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Confirm password: ")
	second, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(first) != string(second) {
		return "", fmt.Errorf("passwords do not match")
	}
	return string(first), nil
}

func newUsersAddCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
		password string
		admin    bool
	)
	cmd := &cobra.Command{
		Use:   "add <username>",
		Short: "Create a local account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			pw, err := readPassword(password)
			if err != nil {
				return err
			}
			user, err := local.CreateUser(db, args[0], pw, admin)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "created user %s (id=%s admin=%t)\n", user.Username, user.ID, user.Admin)
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	cmd.Flags().StringVar(&password, "password", "", "password (prompts when omitted; prefer the prompt)")
	cmd.Flags().BoolVar(&admin, "admin", false, "grant global reach")
	return cmd
}

func newUsersPasswordCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
		password string
	)
	cmd := &cobra.Command{
		Use:   "password <username>",
		Short: "Change a local account's password and revoke its sessions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			pw, err := readPassword(password)
			if err != nil {
				return err
			}
			if err := local.SetPassword(db, args[0], pw); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "password updated for %s; existing sessions revoked\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	cmd.Flags().StringVar(&password, "password", "", "new password (prompts when omitted)")
	return cmd
}

func newUsersListCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List local accounts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			users, err := local.ListUsers(db)
			if err != nil {
				return err
			}
			if len(users) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no local accounts; create one with 'users add'")
				return nil
			}
			var b strings.Builder
			for _, u := range users {
				role := "user"
				if u.Admin {
					role = "admin"
				}
				fmt.Fprintf(&b, "%s\t%s\t%s\n", u.Username, role, u.ID)
			}
			fmt.Fprint(cmd.OutOrStdout(), b.String())
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	return cmd
}

func newUsersDeleteCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
	)
	cmd := &cobra.Command{
		Use:     "delete <username>",
		Short:   "Delete a local account and its sessions",
		Args:    cobra.ExactArgs(1),
		Aliases: []string{"rm"},
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			u, err := local.FindUser(db, args[0])
			if err != nil {
				return err
			}
			if err := local.DeleteUser(db, u.ID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted user %s (id=%s)\n", u.Username, u.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	return cmd
}

func newUsersAdminCmd() *cobra.Command {
	var (
		cfgPath  string
		database string
		revoke   bool
	)
	cmd := &cobra.Command{
		Use:   "admin <username>",
		Short: "Grant (or with --revoke, remove) admin on a local account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openTowerDB(cfgPath, database)
			if err != nil {
				return err
			}
			u, err := local.FindUser(db, args[0])
			if err != nil {
				return err
			}
			if err := local.SetAdmin(db, u.ID, !revoke); err != nil {
				return err
			}
			if revoke {
				fmt.Fprintf(cmd.OutOrStdout(), "revoked admin from %s; existing sessions revoked\n", u.Username)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "granted admin to %s\n", u.Username)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "path to the tower JSON config file")
	cmd.Flags().StringVar(&database, "database", "", "tower database DSN (overrides config)")
	cmd.Flags().BoolVar(&revoke, "revoke", false, "remove admin instead of granting it")
	return cmd
}
