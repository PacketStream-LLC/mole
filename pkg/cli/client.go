package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/PacketStream-LLC/mole/internal/client"
	"github.com/PacketStream-LLC/mole/internal/exportdir"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/spf13/cobra"
)

// newClientCmd builds the `mole` command tree. The root has no action of its own: the
// long-lived process is `mole daemon`, so a bare `mole` cannot block a terminal.
func newClientCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "client",
		Short: "Edge role: export local services and/or consume tunnels",
		Long: "Manage this machine's tunnels and consume tunnels you own.\n\n" +
			"`mole daemon` is the long-running process: it holds the connection to the " +
			"tower and serves the tunnels the tower has assigned to this client. Every " +
			"other command talks to the tower and returns.",
	}

	cmd.AddCommand(newDaemonCmd())
	cmd.AddCommand(newTunnelCmd())
	cmd.AddCommand(newClientListCmd())
	cmd.AddCommand(newClientExportCmd())
	cmd.AddCommand(newClientConnectCmd())
	cmd.AddCommand(newTrafficCmd())
	cmd.AddCommand(newUnregisterCmd())
	cmd.AddCommand(newRenameCmd())
	cmd.AddCommand(newUpdateCmd())
	return cmd
}

// newDaemonCmd runs the client: the long-lived process that serves this machine's
// tunnels.
func newDaemonCmd() *cobra.Command {
	var (
		cfgPath   string
		flags     config.ClientConfig
		statsJSON bool
	)
	cmd := &cobra.Command{
		Use:     "daemon",
		Short:   "Run the client: hold the tower connection and serve assigned tunnels",
		Aliases: []string{"run"},
		Args:    cobra.NoArgs,
		Long: "Run the client. It registers with the tower, then serves the tunnels the " +
			"tower has assigned to this client -- including any defined in the console, " +
			"which appear in no local file.\n\n" +
			"With --auto-export it also works the other way round: every tunnel this " +
			"client can REACH gets a Unix socket in the export directory, so other " +
			"tunnels are available on this machine as file paths. That belongs to the " +
			"daemon because a socket has to outlive the command that asked for it.\n\n" +
			"Every option below can also be set in a config file or by environment " +
			"variable (MOLE_CLIENT_*), so no flags are required. Flags win over the " +
			"environment, which wins over the file.\n\n" +
			"The config file is searched for nearest first: the working directory, then " +
			"the user's config directory, then " + config.SystemConfigDir + " -- so the " +
			"same binary reads a checkout's own file, a person's on a workstation, and the " +
			"system one when it runs as a daemon. Set " + config.ConfigDirEnv + " to use " +
			"somewhere else instead.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := config.DefaultClient()
			if err := config.LoadRole(cfgPath, config.ClientConfigPaths(), &cfg); err != nil {
				return err
			}
			overrideString(cmd, "tower", flags.TowerURL, &cfg.TowerURL)
			overrideString(cmd, "token", flags.Token, &cfg.Token)
			overrideString(cmd, "name", flags.Name, &cfg.Name)
			overrideBool(cmd, "disable-webrtc", flags.DisableWebRTC, &cfg.DisableWebRTC)
			overrideBool(cmd, "disable-traffic-report", flags.DisableTrafficReport, &cfg.DisableTrafficReport)
			overrideStrings(cmd, "ice-server", flags.ICEServers, &cfg.ICEServers)
			overrideBool(cmd, "auto-export", flags.AutoExport, &cfg.AutoExport)
			overrideString(cmd, "export-dir", flags.ExportDir, &cfg.ExportDir)
			overrideBool(cmd, "ephemeral", flags.Ephemeral, &cfg.Ephemeral)
			applyStoredTowerURL(&cfg, cmd.Flags().Changed("tower"))
			if err := resolveClientAuth(cmd.Context(), &cfg); err != nil {
				return err
			}
			// A client with no tunnels starts anyway: the tower assigns them, and none
			// is a normal state.
			ctx, cancel := signalContext()
			defer cancel()

			c := client.NewWithAuthorizer(cfg, clientAuthorizer(cfg))
			fmt.Printf("mole client starting (tower=%s)\n", cfg.TowerURL)
			// Say whether reachable tunnels are being exported, and where, so a
			// mistyped invocation does not look like a working one.
			if cfg.ExportsEnabled() {
				fmt.Printf("exporting reachable tunnels as sockets in %s\n", exportDirOf(cfg))
			} else {
				fmt.Printf("not exporting reachable tunnels (pass --export-dir to expose them locally)\n")
			}
			if statsJSON {
				go printStats(ctx, c, cmd.OutOrStdout())
			}
			return c.Run(ctx)
		},
	}
	cmd.Flags().BoolVar(&statsJSON, "stats-json", false, "print what this client served, relayed and peer-to-peer, "+
		"to stdout as a JSON line whenever it changes; for a program that shows it")
	cmd.AddCommand(newDaemonInstallCmd(), newDaemonUninstallCmd())
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&flags.TowerURL, "tower", "", "tower base URL")
	cmd.Flags().StringVar(&flags.Token, "token", "", "authentication token")
	cmd.Flags().StringVar(&flags.Name, "name", "",
		"name this client reports to the tower (default: the host name); a rename in the console takes precedence")
	// No listen flags: a client never listens. It dials a server and holds that session
	// open for the server to open streams back down.
	cmd.Flags().BoolVar(&flags.DisableWebRTC, "disable-webrtc", false,
		"turn off the peer-to-peer path for \"direct\" tunnels. It is on by default: it "+
			"binds no port, both peers dial out, and a session that cannot negotiate one "+
			"falls back to a server anyway")
	cmd.Flags().BoolVar(&flags.DisableTrafficReport, "disable-traffic-report", false,
		"do not tell the tower how much this client served peer to peer. It is reported by "+
			"default, so `mole traffic` and the console can show it; it is never billed")
	cmd.Flags().StringSliceVar(&flags.ICEServers, "ice-server", nil,
		"STUN/TURN URL for the peer-to-peer path (repeatable); TURN takes turn:user:pass@host:port")
	// Reaching other tunnels from this machine. The daemon holds the socket open,
	// because a listener lives only as long as the connection serving it; see
	// internal/client/export.go.
	cmd.Flags().BoolVar(&flags.Ephemeral, "ephemeral", false,
		"delete this client's identity from the tower when it stops, for a client that "+
			"is not coming back (a one-shot container, a CI job). It persists no id and "+
			"re-attaches as nothing")
	cmd.Flags().StringVar(&flags.ExportDir, "export-dir", "",
		"expose every tunnel this client can reach as a Unix socket in this directory, "+
			"named <tunnel-id>.sock. Setting it is what enables exporting")
	cmd.Flags().BoolVar(&flags.AutoExport, "auto-export", false,
		"export reachable tunnels into the default directory ("+
			config.DefaultClientExportDir()+"); unnecessary if --export-dir is set")
	return cmd
}

// exportDirOf reports where the daemon puts its export sockets, for the startup line.
func exportDirOf(cfg config.ClientConfig) string {
	if cfg.ExportDir != "" {
		return cfg.ExportDir
	}
	return config.DefaultClientExportDir()
}

// clientFlags registers the shared --config/--tower/--token flags and returns a
// resolver that loads config and applies flag overrides.
func clientFlags(cmd *cobra.Command) func() (config.ClientConfig, error) {
	var (
		cfgPath  string
		towerURL string
		token    string
	)
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&towerURL, "tower", "", "tower base URL")
	cmd.Flags().StringVar(&token, "token", "", "authentication token")
	return func() (config.ClientConfig, error) {
		cfg := config.DefaultClient()
		if err := config.LoadRole(cfgPath, config.ClientConfigPaths(), &cfg); err != nil {
			return cfg, err
		}
		if cmd.Flags().Changed("tower") {
			cfg.TowerURL = towerURL
		}
		if cmd.Flags().Changed("token") {
			cfg.Token = token
		}
		applyStoredTowerURL(&cfg, cmd.Flags().Changed("tower"))
		if err := resolveClientAuth(cmd.Context(), &cfg); err != nil {
			return cfg, err
		}
		return cfg, nil
	}
}

// connect signs in for one short-lived command (list, export, connect) under an
// ephemeral client id. The tower keeps one live RPC socket per client id, so reusing
// the daemon's id would displace the running daemon; reach comes from the credential's
// owner, so a fresh id reaches the same tunnels.
func connect(ctx context.Context, cfg config.ClientConfig) (*molesdk.Client, error) {
	return molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  cfg.TowerURL,
		Authorize: clientAuthorizer(cfg),
		Name:      cfg.Name,
		Ephemeral: true,
	})
}

// printStats writes the client's counters as one JSON line each time they have changed.
func printStats(ctx context.Context, c *client.Client, out io.Writer) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var last client.Stats
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if now := c.Stats(); now != last {
				last = now
				_ = json.NewEncoder(out).Encode(map[string]client.Stats{"stats": now})
			}
		}
	}
}

func newClientListCmd() *cobra.Command {
	var (
		query  string
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List tunnels the client is allowed to access",
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&query, "q", "", "optional name filter")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the tunnels as JSON, with the client each is on")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := context.Background()
		if asJSON {
			// Over REST: something polling this must not register a client each time.
			return writeTunnelsJSON(ctx, cmd.OutOrStdout(), tunnelREST(cmd, cfg), cfg, query, "", false)
		}
		c, err := connect(ctx, cfg)
		if err != nil {
			return err
		}
		defer c.Close()

		tunnels, err := c.ListTunnels(ctx, query)
		if err != nil {
			return err
		}
		if len(tunnels) == 0 {
			fmt.Println("no accessible tunnels")
			return nil
		}
		for _, t := range tunnels {
			fmt.Printf("%s\t%s\t[%s]\t(client %s)\n", t.ID, t.Name, modeLabel(string(t.Mode), string(t.Protocol), false), t.ClientID)
		}
		return nil
	}
	return cmd
}

func newClientExportCmd() *cobra.Command {
	var (
		uds, tcp, udp string
	)
	cmd := &cobra.Command{
		Use:   "export <tunnel-id>",
		Short: "Export a reachable tunnel to a local UDS, TCP or UDP listener",
		Args:  cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&uds, "uds", "", "export to a Unix domain socket at this path")
	cmd.Flags().StringVar(&tcp, "tcp", "", "export to a TCP listener at this address (e.g. 127.0.0.1:15432)")
	cmd.Flags().StringVar(&udp, "udp", "", "export a UDP tunnel to a UDP port at this address (e.g. 127.0.0.1:15353)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := oneListener(uds, tcp, udp); err != nil {
			return err
		}
		cfg, err := resolve()
		if err != nil {
			return err
		}

		ctx, cancel := signalContext()
		defer cancel()

		c, err := connect(ctx, cfg)
		if err != nil {
			return err
		}
		defer c.Close()

		exp, err := startExport(ctx, c, args[0], uds, tcp, udp)
		if err != nil {
			return err
		}
		defer exp.Close()

		// The export outlives the tower connection: a tower restarting for a deploy
		// drops it, and the listener keeps accepting while it is reopened.
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-c.Closed():
			}
			if ctx.Err() != nil {
				return nil
			}
			logs.Warnf("lost the tower; reconnecting")
			if err := c.Rejoin(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("lost the tower: %w", err)
			}
			logs.Warnf("reconnected to the tower")
		}
	}
	return cmd
}

func newClientConnectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "connect <tunnel-id>",
		Short: "Open a tunnel and pipe it to STDIN/STDOUT (e.g. as a ProxyCommand)",
		Args:  cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}

		ctx, cancel := signalContext()
		defer cancel()

		c, err := connect(ctx, cfg)
		if err != nil {
			return err
		}
		defer c.Close()

		conn, err := c.Dial(ctx, args[0])
		if err != nil {
			return err
		}
		defer conn.Close()
		// A pipe does not say where one datagram ends.
		if _, udp := conn.(*transport.DatagramConn); udp {
			return errors.New("this is a UDP tunnel: reach it with `mole export --udp`")
		}

		pipe(ctx, conn, os.Stdin, os.Stdout)
		return nil
	}
	return cmd
}

// pipe carries in to conn and conn to out until the far end closes or ctx ends. The end
// of in does not end it, or a request piped in whole would lose its response: a stream
// that can half-close is told no more is coming. A blocking read of in is never waited
// on, since it does not unblock when the far end closes.
func pipe(ctx context.Context, conn net.Conn, in io.Reader, out io.Writer) {
	go func() {
		_, _ = io.Copy(conn, in)
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, conn)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// oneListener checks the values, not that a flag was given: an empty address, such as an
// unset variable, would listen on every interface.
func oneListener(addrs ...string) error {
	given := 0
	for _, a := range addrs {
		if a != "" {
			given++
		}
	}
	if given != 1 {
		return errors.New("exactly one of --uds, --tcp or --udp must be set")
	}
	return nil
}

// startExport serves a tunnel on the one listener named, which has to be of its kind.
func startExport(ctx context.Context, c *molesdk.Client, tunnelID, uds, tcp, udp string) (io.Closer, error) {
	// A tower that cannot say is not a reason to fail: the first connection will.
	if t, err := c.GetTunnel(ctx, tunnelID); err == nil && (t.Protocol == molesdk.ProtocolUDP) != (udp != "") {
		if udp != "" {
			return nil, fmt.Errorf("%s is a TCP tunnel: export it with --tcp or --uds", t.Name)
		}
		return nil, fmt.Errorf("%s is a UDP tunnel: export it with --udp", t.Name)
	}
	if udp != "" {
		pc, err := net.ListenPacket("udp", udp)
		if err != nil {
			return nil, err
		}
		fmt.Printf("exporting tunnel %s on udp:%s\n", tunnelID, pc.LocalAddr())
		return c.ExportPacket(ctx, tunnelID, pc), nil
	}
	ln, desc, err := openExportListener(uds, tcp)
	if err != nil {
		return nil, err
	}
	fmt.Printf("exporting tunnel %s on %s\n", tunnelID, desc)
	return c.Export(ctx, tunnelID, ln), nil
}

func openExportListener(uds, tcp string) (net.Listener, string, error) {
	if uds != "" {
		if err := exportdir.RemoveStaleSocket(uds); err != nil {
			return nil, "", err
		}
		ln, err := net.Listen("unix", uds)
		if err != nil {
			return nil, "", err
		}
		return ln, "unix:" + uds, nil
	}
	ln, err := net.Listen("tcp", tcp)
	if err != nil {
		return nil, "", err
	}
	return ln, "tcp:" + tcp, nil
}

// newUnregisterCmd removes a client from the tower, with the tunnels it serves. Signing
// out leaves the client registered, so this is how a machine is taken off the account.
func newUnregisterCmd() *cobra.Command {
	var (
		clientID string
		yes      bool
	)
	cmd := &cobra.Command{
		Use:   "unregister",
		Short: "Remove this machine's client, and its tunnels, from the tower",
		Long: "Remove a client from the tower together with every tunnel it serves. " +
			"Without --client it is this machine's: its local identity is forgotten too, " +
			"so the next `mole daemon` registers as a new client.",
		Args: cobra.NoArgs,
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&clientID, "client", "", "client to remove (defaults to this one)")
	cmd.Flags().BoolVar(&yes, "yes", false, "remove without asking again")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		rest := tunnelREST(cmd, cfg)

		st, err := config.LoadState(cfg.StateFile)
		if err != nil {
			return err
		}
		id := clientID
		if id == "" {
			id = st.ID
		}
		if id == "" {
			return fmt.Errorf("this machine has no client registered with %s; name one with --client", cfg.TowerURL)
		}

		tunnels, err := rest.ListTunnels(ctx, "")
		if err != nil {
			return err
		}
		n := 0
		for _, t := range tunnels.Tunnels {
			if t.ClientID == id {
				n++
			}
		}
		if !yes {
			return fmt.Errorf("this removes client %s and its %d tunnel(s) for good; repeat with --yes", id, n)
		}

		err = rest.DeleteClient(ctx, id)
		// The tower no longer knowing this machine's client is the state asked for.
		var refused *towerclient.StatusError
		gone := errors.As(err, &refused) && refused.Status == http.StatusNotFound
		if err != nil && !(gone && id == st.ID) {
			return err
		}
		if id == st.ID {
			if err := os.Remove(cfg.StateFile); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("the client is removed, but its local identity is not: %w", err)
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "removed client %s and %d tunnel(s)\n", id, n)
		return nil
	}
	return cmd
}

// newRenameCmd names a client at the tower, in place of the hostname it reports.
func newRenameCmd() *cobra.Command {
	var clientID string
	cmd := &cobra.Command{
		Use:   "rename <name>",
		Short: "Rename this machine's client",
		Long: "Give a client a name that holds across its reconnects. An empty name " +
			"(\"\") returns it to the one the machine reports.",
		Args: cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&clientID, "client", "", "client to rename (defaults to this one)")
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
		c, err := rest.RenameClient(ctx, id, args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "client %s is now called %s\n", c.ID, c.Name)
		return nil
	}
	return cmd
}
