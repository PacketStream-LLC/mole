package cli

// Tunnel administration. These commands write to the tower and return; they need no
// daemon running. The tower pushes a new tunnel to a running daemon, or serves it once
// one starts.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	cmd.AddCommand(newTunnelAddCmd(), newTunnelEditCmd(), newTunnelRemoveCmd(), newTunnelListCmd())
	return cmd
}

// tunnelJSON is a tunnel as --json prints it. Target and ProxyProtocol are there only
// where the tower lets this caller manage the tunnel.
type tunnelJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ClientID   string `json:"client_id"`
	ClientName string `json:"client_name,omitempty"`
	// ClientConnected says whether the client is on the tower now; absent where the
	// caller may not list clients.
	ClientConnected *bool                         `json:"client_connected,omitempty"`
	Target          string                        `json:"target,omitempty"`
	Mode            protocol.TunnelMode           `json:"mode"`
	Protocol        protocol.TunnelProtocol       `json:"protocol,omitempty"`
	ProxyProtocol   protocol.ProxyProtocolVersion `json:"proxy_protocol,omitempty"`
	DirectOnly      bool                          `json:"direct_only,omitempty"`
}

// modeLabel is a tunnel's mode as the human-readable output shows it. A UDP tunnel says so.
func modeLabel(mode protocol.TunnelMode, proto protocol.TunnelProtocol, directOnly bool) string {
	if proto != protocol.ProtocolTCP {
		mode = proto + ", " + mode
	}
	if directOnly {
		mode += ", no relay"
	}
	return mode
}

// tunnelsJSON is what both lists print under --json. ClientID is this machine's
// client, empty before it has registered, so a reader can tell its own tunnels apart.
type tunnelsJSON struct {
	ClientID string       `json:"client_id"`
	Tunnels  []tunnelJSON `json:"tunnels"`
}

// writeTunnelsJSON prints the tunnels the caller can reach. mine narrows them to the
// client named, or this machine's, and adds their targets; otherwise each row says
// which client exports it.
func writeTunnelsJSON(ctx context.Context, out io.Writer, rest *towerclient.REST, cfg config.ClientConfig, query, clientID string, mine bool) error {
	resp, err := rest.ListTunnels(ctx, query)
	if err != nil {
		return err
	}
	res := tunnelsJSON{Tunnels: []tunnelJSON{}}
	if st, err := config.LoadState(cfg.StateFile); err == nil {
		res.ClientID = st.ID
	}
	want := ""
	names := map[string]string{}
	connected := map[string]*bool{}
	if mine {
		if want = clientID; want == "" {
			want = res.ClientID
		}
	} else if list, err := rest.ListClients(ctx, ""); err == nil {
		// A name is decoration: a caller who may not list clients still gets the ids.
		for _, c := range list.Clients {
			names[c.ID] = c.Name
			connected[c.ID] = &c.Connected
		}
	}
	for _, t := range resp.Tunnels {
		if want != "" && t.ClientID != want {
			continue
		}
		row := tunnelJSON{ID: t.ID, Name: t.Name, ClientID: t.ClientID, ClientName: names[t.ClientID], ClientConnected: connected[t.ClientID], Mode: t.Mode, Protocol: t.Protocol, DirectOnly: t.DirectOnly}
		if mine {
			// A tunnel the caller reaches but may not manage keeps its target to itself; a tower that fails is an error.
			d, err := rest.GetTunnelConfig(ctx, t.ID)
			var refused *towerclient.StatusError
			if err == nil {
				row.Target, row.ProxyProtocol = d.Target, d.ProxyProtocol
			} else if !errors.As(err, &refused) || (refused.Status != http.StatusForbidden && refused.Status != http.StatusNotFound) {
				return err
			}
		}
		res.Tunnels = append(res.Tunnels, row)
	}
	return json.NewEncoder(out).Encode(res)
}

func tunnelREST(cmd *cobra.Command, cfg config.ClientConfig) *towerclient.REST {
	_ = cmd
	return towerclient.NewREST(cfg.TowerURL, clientAuthorizer(cfg))
}

// resolveClientID determines which client a tunnel belongs to: --client if given, else
// this machine's client from the state file. A state file naming a client the tower
// does not know is reported as such, since the tower's bare 404 would not say why.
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
	// No local identity yet: a single visible client is unambiguous, more than one
	// needs --client.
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
		proto         string
		clientID      string
		proxyProtocol string
		directOnly    bool
		asJSON        bool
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
	cmd.Flags().StringVar(&name, "name", "", "tunnel name (defaults to the target's port, with \"-udp\" after it for a UDP tunnel)")
	cmd.Flags().StringVar(&proto, "protocol", "", "what the target speaks: \"tcp\" (default) or \"udp\"; it cannot be changed later")
	cmd.Flags().StringVar(&mode, "mode", "", "\"direct\" for peer-to-peer with a relayed fallback (default), or \"relayed\"")
	cmd.Flags().StringVar(&clientID, "client", "", "client to define it on (defaults to this one)")
	cmd.Flags().StringVar(&proxyProtocol, "proxy-protocol", "",
		"send the target a PROXY protocol header carrying the end user's address: \"v1\" or \"v2\" (default none)")
	cmd.Flags().BoolVar(&directOnly, "direct-only", false,
		"with --mode direct: refuse a connection rather than relay it when peer-to-peer cannot be set up")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the tunnel as JSON")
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
			// So a service on one port over both can have both added without a name.
			if proto == protocol.ProtocolUDP {
				name += "-udp"
			}
		}

		tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
			ClientID: id,
			Name:     name,
			Target:   target,
			Mode:     mode,
			Protocol: proto,

			ProxyProtocol: proxyProtocol,
			DirectOnly:    directOnly,
		})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			return json.NewEncoder(out).Encode(tun)
		}
		fmt.Fprintf(out, "added tunnel %s (%s -> %s, %s)\n", tun.ID, tun.Name, tun.Target, modeLabel(tun.Mode, tun.Protocol, tun.DirectOnly))
		fmt.Fprintln(cmd.ErrOrStderr(),
			"A running client picks this up immediately; otherwise it is served when one starts.")
		return nil
	}
	return cmd
}

func newTunnelEditCmd() *cobra.Command {
	var (
		name          string
		target        string
		mode          string
		clientID      string
		proxyProtocol string
		directOnly    bool
		asJSON        bool
	)
	cmd := &cobra.Command{
		Use:   "edit <name-or-id>",
		Short: "Change a tunnel's name, target, mode, PROXY protocol or relayed fallback",
		Long: "Change a tunnel in place: it keeps its id, so whoever connects to it does not " +
			"have to be told. Only the flags given are changed.",
		Args: cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&target, "target", "", "new target, e.g. 127.0.0.1:8080 or just 8080 for localhost")
	cmd.Flags().StringVar(&mode, "mode", "", "\"relayed\" or \"direct\" for peer-to-peer")
	cmd.Flags().StringVar(&clientID, "client", "", "client the tunnel belongs to (defaults to this one)")
	cmd.Flags().StringVar(&proxyProtocol, "proxy-protocol", "", "\"v1\" or \"v2\"; empty turns the header off")
	cmd.Flags().BoolVar(&directOnly, "direct-only", false,
		"for a direct tunnel: refuse a connection rather than relay it when peer-to-peer cannot be set up; --direct-only=false turns it off")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the tunnel as JSON")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		// A flag left out is left alone, which an empty value cannot say.
		var req protocol.UpdateTunnelRequest
		given := cmd.Flags().Changed
		if given("name") {
			req.Name = &name
		}
		if given("target") {
			target = normalizeTarget(target)
			req.Target = &target
		}
		if given("mode") {
			m := protocol.TunnelMode(mode)
			req.Mode = &m
		}
		if given("proxy-protocol") {
			v := protocol.ProxyProtocolVersion(proxyProtocol)
			req.ProxyProtocol = &v
		}
		if given("direct-only") {
			req.DirectOnly = &directOnly
		}
		if req == (protocol.UpdateTunnelRequest{}) {
			return fmt.Errorf("nothing to change: give --name, --target, --mode, --proxy-protocol or --direct-only")
		}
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
		tun, err := rest.UpdateTunnel(ctx, id, req)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			return json.NewEncoder(out).Encode(tun)
		}
		fmt.Fprintf(out, "changed tunnel %s (%s -> %s, %s)\n", tun.ID, tun.Name, tun.Target, modeLabel(tun.Mode, tun.Protocol, tun.DirectOnly))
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
	var (
		clientID string
		asJSON   bool
	)
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List this client's tunnels",
		Aliases: []string{"ls"},
		Args:    cobra.NoArgs,
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&clientID, "client", "",
		"list this client's tunnels instead; empty lists every tunnel the caller can reach")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the tunnels as JSON, with their targets")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		rest := tunnelREST(cmd, cfg)
		if asJSON {
			return writeTunnelsJSON(ctx, cmd.OutOrStdout(), rest, cfg, "", clientID, true)
		}

		resp, err := rest.ListTunnels(ctx, "")
		if err != nil {
			return err
		}
		// Default to this machine's own tunnels. Without a state file, show everything
		// the caller can reach.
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
			// No target column: the tower does not disclose where a tunnel points in
			// the consumer's view.
			fmt.Fprintf(out, "%s\t%s\t[%s]\n", t.ID, t.Name, modeLabel(t.Mode, t.Protocol, t.DirectOnly))
			shown++
		}
		if shown == 0 {
			fmt.Fprintln(out, "no tunnels")
		}
		return nil
	}
	return cmd
}

// resolveTunnelRef turns a name or an id into a tunnel id. A name is unique only within
// a client, so resolving one needs the client.
func resolveTunnelRef(ctx context.Context, rest *towerclient.REST, cfg config.ClientConfig, clientID, ref string) (string, error) {
	resp, err := rest.ListTunnels(ctx, "")
	if err != nil {
		return "", err
	}
	// An exact id match wins, or a tunnel named like another's id would shadow it.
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

// normalizeTarget accepts a bare port as shorthand for a loopback address. Anything
// with a colon is already an address.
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
