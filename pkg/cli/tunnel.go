package cli

// Tunnel administration from the command line.
//
// These are CONTROL commands: they write to the tower and return. They never become the
// data plane, and they do not need a daemon running.
//
// That works because the tower is the single source of truth for tunnels. A tunnel added
// here is a row in the tower's database; the tower pushes the client its assignment, and
// a running daemon picks it up without a restart. With no daemon running the tunnel still
// exists and is served as soon as one starts -- the same situation as a closed laptop.
//
// "Export" is what a client DOES with a tunnel, not a command: `tunnel add` is how one
// comes to exist.

import (
	"context"
	"fmt"
	"strings"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/spf13/cobra"
)

func newTunnelCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tunnel",
		Short: "Add, remove and list this client's tunnels",
		Long: "Manage the tunnels this client exports.\n\n" +
			"These commands write to the tower and return immediately. The tower holds the " +
			"tunnels and pushes them to the client, so a running client picks up a change " +
			"without restarting, and a tunnel added while nothing is running is served as " +
			"soon as it starts.",
	}
	cmd.AddCommand(newTunnelAddCmd(), newTunnelRemoveCmd(), newTunnelListCmd())
	return cmd
}

// tunnelREST resolves the tower and credential, returning an authenticated REST client.
func tunnelREST(cmd *cobra.Command, cfg config.ClientConfig) *towerclient.REST {
	_ = cmd
	return towerclient.NewREST(cfg.TowerURL, clientAuthorizer(cfg))
}

// resolveClientID determines which client a tunnel belongs to.
//
// The default is THIS machine's client, taken from the state file a registration
// persisted -- that is what makes `mole tunnel add` mean "on this client" without an
// operator having to look an id up. An explicit --client overrides it, which is how one
// machine administers another's tunnels.
//
// A state file that names a client the tower does not know is reported as such rather
// than passed through: the tower would answer 404 for a client the caller cannot see,
// and "no such client" is not the useful half of that.
func resolveClientID(ctx context.Context, rest *towerclient.REST, cfg config.ClientConfig, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	st, err := config.LoadState(cfg.StateFile)
	if err != nil {
		return "", err
	}
	if st.ID != "" {
		return st.ID, nil
	}
	// No local identity yet. If exactly one client is visible, it is unambiguous which
	// one was meant; more than one needs saying.
	list, err := rest.ListClients(ctx, "")
	if err != nil {
		return "", fmt.Errorf("this client has not registered yet, and listing clients failed: %w", err)
	}
	switch len(list.Clients) {
	case 0:
		return "", fmt.Errorf("this client has not registered with %s yet: run `mole daemon` "+
			"once so the tower issues it an id, or name one with --client", cfg.TowerURL)
	case 1:
		return list.Clients[0].ID, nil
	default:
		var names []string
		for _, c := range list.Clients {
			label := c.ID
			if c.Name != "" {
				label = c.Name + " (" + c.ID + ")"
			}
			names = append(names, label)
		}
		return "", fmt.Errorf("this client has not registered yet, and several clients exist; "+
			"name one with --client: %s", strings.Join(names, ", "))
	}
}

func newTunnelAddCmd() *cobra.Command {
	var (
		name          string
		mode          string
		clientID      string
		proxyProtocol string
	)
	cmd := &cobra.Command{
		Use:   "add <target>",
		Short: "Define a tunnel on this client",
		Long: "Define a tunnel. The target is the local address this client forwards to, " +
			"e.g. 127.0.0.1:8080 or just 8080 for localhost.\n\n" +
			"The tunnel is recorded in the tower, so it survives this client restarting " +
			"and does not need to be in any config file.",
		Args: cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&name, "name", "", "tunnel name (defaults to the target's port)")
	cmd.Flags().StringVar(&mode, "mode", "", "\"relayed\" (default) or \"direct\" for peer-to-peer")
	cmd.Flags().StringVar(&clientID, "client", "", "client to define it on (defaults to this one)")
	cmd.Flags().StringVar(&proxyProtocol, "proxy-protocol", "",
		"send the target a PROXY protocol header carrying the end user's address: \"v1\" or \"v2\" (default none)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		rest := tunnelREST(cmd, cfg)

		id, err := resolveClientID(ctx, rest, cfg, clientID)
		if err != nil {
			return err
		}
		target := normalizeTarget(args[0])
		if name == "" {
			name = defaultTunnelName(target)
		}

		tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
			ClientID: id,
			Name:     name,
			Target:   target,
			Mode:     mode,

			ProxyProtocol: proxyProtocol,
		})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "added tunnel %s (%s -> %s, %s)\n", tun.ID, tun.Name, tun.Target, tun.Mode)
		fmt.Fprintln(cmd.ErrOrStderr(),
			"A running client picks this up immediately; otherwise it is served when one starts.")
		return nil
	}
	return cmd
}

func newTunnelRemoveCmd() *cobra.Command {
	var clientID string
	cmd := &cobra.Command{
		Use:     "remove <name-or-id>",
		Short:   "Remove a tunnel",
		Aliases: []string{"rm"},
		Args:    cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&clientID, "client", "", "client the tunnel belongs to (defaults to this one)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		rest := tunnelREST(cmd, cfg)

		id, err := resolveTunnelRef(ctx, rest, cfg, clientID, args[0])
		if err != nil {
			return err
		}
		if err := rest.DeleteTunnel(ctx, id); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "removed tunnel %s\n", id)
		return nil
	}
	return cmd
}

func newTunnelListCmd() *cobra.Command {
	var clientID string
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List this client's tunnels",
		Aliases: []string{"ls"},
		Args:    cobra.NoArgs,
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&clientID, "client", "",
		"list this client's tunnels instead; empty lists every tunnel the caller can reach")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		rest := tunnelREST(cmd, cfg)

		resp, err := rest.ListTunnels(ctx, "")
		if err != nil {
			return err
		}
		// Default to this machine's own tunnels, since that is what "my tunnels" means
		// from a client. A state file is not required: without one, everything the
		// caller can reach is shown rather than nothing.
		want := clientID
		if want == "" {
			if st, err := config.LoadState(cfg.StateFile); err == nil {
				want = st.ID
			}
		}

		out := cmd.OutOrStdout()
		shown := 0
		for _, t := range resp.Tunnels {
			if want != "" && t.ClientID != want {
				continue
			}
			// The target is deliberately absent: this listing is the consumer's view of a
			// tunnel, and the tower does not disclose where one points here.
			fmt.Fprintf(out, "%s\t%s\t[%s]\n", t.ID, t.Name, t.Mode)
			shown++
		}
		if shown == 0 {
			fmt.Fprintln(out, "no tunnels")
		}
		return nil
	}
	return cmd
}

// resolveTunnelRef turns a name or an id into a tunnel id.
//
// A name is accepted because that is what an operator remembers, and it is unique within
// a client -- which is also why resolving one needs to know which client is meant.
func resolveTunnelRef(ctx context.Context, rest *towerclient.REST, cfg config.ClientConfig, clientID, ref string) (string, error) {
	resp, err := rest.ListTunnels(ctx, "")
	if err != nil {
		return "", err
	}
	// An exact id match wins outright: an id is unambiguous, and a tunnel named like
	// another's id would otherwise shadow it.
	for _, t := range resp.Tunnels {
		if t.ID == ref {
			return t.ID, nil
		}
	}

	want := clientID
	if want == "" {
		if st, err := config.LoadState(cfg.StateFile); err == nil {
			want = st.ID
		}
	}
	var matches []protocol.TunnelInfo
	for _, t := range resp.Tunnels {
		if t.Name != ref {
			continue
		}
		if want != "" && t.ClientID != want {
			continue
		}
		matches = append(matches, t)
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no tunnel called %q", ref)
	case 1:
		return matches[0].ID, nil
	default:
		var ids []string
		for _, t := range matches {
			ids = append(ids, t.ID+" (client "+t.ClientID+")")
		}
		return "", fmt.Errorf("several tunnels are called %q; name one by id: %s",
			ref, strings.Join(ids, ", "))
	}
}

// normalizeTarget accepts a bare port as shorthand for a loopback address.
//
// "8080" meaning "the service on this machine's port 8080" is what an operator types,
// and a client-local target is on loopback in the overwhelmingly common case. Anything
// containing a colon is already an address and is passed through untouched.
func normalizeTarget(target string) string {
	t := strings.TrimSpace(target)
	if t == "" || strings.ContainsAny(t, ":/") {
		return t
	}
	if isAllDigits(t) {
		return "127.0.0.1:" + t
	}
	return t
}

// defaultTunnelName names a tunnel after its port, so `tunnel add 8080` needs no --name.
func defaultTunnelName(target string) string {
	if i := strings.LastIndex(target, ":"); i >= 0 && i < len(target)-1 {
		return target[i+1:]
	}
	return target
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}
