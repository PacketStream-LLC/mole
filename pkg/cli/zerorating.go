package cli

import (
	"fmt"
	"text/tabwriter"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/spf13/cobra"
)

func newZeroRatingCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "zero-rating",
		Short: "Exempt clients, servers or users from relay billing (admin)",
		Long: "Relayed traffic counts against the owner of the tunnel, whoever consumes it. A zero " +
			"rating exempts the relayed sessions that involve:\n\n" +
			"  client  a client, consuming or exporting\n" +
			"  server  a server, carrying the session or consuming\n" +
			"  user    any agent signed in with an account, consuming or exporting\n\n" +
			"Those sessions do not use up the owner's quota, and still work once it is used up. " +
			"A change applies to new sessions; open ones keep their rating. Every client can pick " +
			"a public server to attach to, so exempt only a server started with " +
			"--allow-ingress=false. Requires an admin token.",
	}
	cmd.AddCommand(newZeroRatingListCmd(), newZeroRatingAddCmd(), newZeroRatingRemoveCmd())
	return cmd
}

// adminREST adds the server role's tower and token flags to cmd.
func adminREST(cmd *cobra.Command) func() (*towerclient.REST, error) {
	resolve := serverFlags(cmd)
	return func() (*towerclient.REST, error) {
		cfg, err := resolve()
		if err != nil {
			return nil, err
		}
		return towerclient.NewREST(cfg.TowerURL, auth.BearerAuthorizer(cfg.Token)), nil
	}
}

func newZeroRatingListCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "list", Short: "List who is exempt", Args: cobra.NoArgs}
	rest := adminREST(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		r, err := rest()
		if err != nil {
			return err
		}
		resp, err := r.ListZeroRatings(cmd.Context())
		if err != nil {
			return err
		}
		if len(resp.ZeroRatings) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "nothing is zero-rated")
			return nil
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "KIND\tID\tNAME\tSINCE\tBY\tNOTE")
		for _, z := range resp.ZeroRatings {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
				z.Kind, z.ID, orDash(z.Name), z.CreatedAt, orDash(z.CreatedBy), orDash(z.Note))
		}
		return tw.Flush()
	}
	return cmd
}

func newZeroRatingAddCmd() *cobra.Command {
	var note string
	cmd := &cobra.Command{
		Use:     "add <client|server|user> <id>",
		Short:   "Exempt a client, server or user",
		Args:    cobra.ExactArgs(2),
		Example: "  mole-server zero-rating add user edge-proxy --note \"our own front proxies\"",
	}
	rest := adminREST(cmd)
	cmd.Flags().StringVar(&note, "note", "", "why, for whoever reads the list later")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		r, err := rest()
		if err != nil {
			return err
		}
		z, err := r.SetZeroRating(cmd.Context(), protocol.SetZeroRatingRequest{Kind: args[0], ID: args[1], Note: note})
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "new relayed sessions of %s %s are zero-rated\n", z.Kind, z.ID)
		return nil
	}
	return cmd
}

func newZeroRatingRemoveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <client|server|user> <id>",
		Short: "Bill a client, server or user again",
		Args:  cobra.ExactArgs(2),
	}
	rest := adminREST(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		r, err := rest()
		if err != nil {
			return err
		}
		if err := r.DeleteZeroRating(cmd.Context(), args[0], args[1]); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s is not zero-rated\n", args[0], args[1])
		return nil
	}
	return cmd
}
