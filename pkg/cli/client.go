package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/PacketStream-LLC/mole/internal/client"
	"github.com/PacketStream-LLC/mole/internal/exportdir"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/spf13/cobra"
)

// newClientCmd builds the `mole` command tree. A client is the single edge role: it
// signs in to the tower, MAY export local services as tunnels, and can connect to
// tunnels it owns.
//
// The tree has no action of its own. Running the long-lived process is `mole daemon`,
// named rather than implied: everything else here returns in a moment, and a bare
// `mole` that instead blocked forever is a surprising thing to discover by typing the
// binary's name. It also makes the two halves legible in a service unit and in
// `--help` -- one command runs, the rest control.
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
	return cmd
}

// newDaemonCmd runs the client: the long-lived process that serves this machine's
// tunnels.
func newDaemonCmd() *cobra.Command {
	var (
		cfgPath string
		flags   config.ClientConfig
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
			overrideStrings(cmd, "ice-server", flags.ICEServers, &cfg.ICEServers)
			overrideBool(cmd, "auto-export", flags.AutoExport, &cfg.AutoExport)
			overrideString(cmd, "export-dir", flags.ExportDir, &cfg.ExportDir)
			overrideBool(cmd, "ephemeral", flags.Ephemeral, &cfg.Ephemeral)
			applyStoredTowerURL(&cfg, cmd.Flags().Changed("tower"))
			if err := resolveClientAuth(cmd.Context(), &cfg); err != nil {
				return err
			}
			// A client with no tunnels assigned to it yet starts anyway.
			//
			// The tower is the single source of truth for which tunnels this client
			// serves, and registration returns its whole assignment; none of it appears
			// in any local file. So a client serving nothing is a normal state, not a
			// misconfiguration: it is reachable, and gains tunnels as they are assigned.
			ctx, cancel := signalContext()
			defer cancel()

			c := client.NewWithAuthorizer(cfg, clientAuthorizer(cfg))
			fmt.Printf("mole client starting (tower=%s)\n", cfg.TowerURL)
			// Say whether reachable tunnels are being exported, and where. Silence here
			// is what made a mistyped invocation look like a working one: the daemon
			// started, said nothing, and left no sockets anywhere.
			if cfg.ExportsEnabled() {
				fmt.Printf("exporting reachable tunnels as sockets in %s\n", exportDirOf(cfg))
			} else {
				fmt.Printf("not exporting reachable tunnels (pass --export-dir to expose them locally)\n")
			}
			return c.Run(ctx)
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&flags.TowerURL, "tower", "", "tower base URL")
	cmd.Flags().StringVar(&flags.Token, "token", "", "authentication token")
	cmd.Flags().StringVar(&flags.Name, "name", "",
		"name this client reports to the tower (default: the host name); a rename in the console takes precedence")
	// There are deliberately no listen flags here. A client never listens: it dials a
	// server and holds that session open for the server to open streams back down.
	cmd.Flags().BoolVar(&flags.DisableWebRTC, "disable-webrtc", false,
		"turn off the peer-to-peer path for \"direct\" tunnels. It is on by default: it "+
			"binds no port, both peers dial out, and a session that cannot negotiate one "+
			"falls back to a server anyway")
	cmd.Flags().StringSliceVar(&flags.ICEServers, "ice-server", nil,
		"STUN/TURN URL for the peer-to-peer path (repeatable); TURN takes turn:user:pass@host:port")
	// Reaching OTHER tunnels from this machine. The daemon is what holds the socket
	// open, because a listener lives only as long as the connection serving it -- see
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

// exportDirOf reports where the daemon will put its export sockets, so the startup
// line names the directory an operator has to look in rather than leaving them to infer
// the default.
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

// connect opens a molesdk client (consumer) from the resolved client config.
//
// It deliberately passes NO state file, so every invocation registers as a fresh,
// ephemeral client id.
//
// Presenting the daemon's own id here was a correctness bug, not a preference. The tower
// keys one live RPC socket per client id, so a consumer signing in as the daemon's id
// displaced the daemon's socket -- and when the short-lived command exited, the daemon
// was left connected but unreachable, with every tunnel it served dark until it
// reconnected. Running `mole list` took the machine's tunnels down.
//
// An ephemeral id is sufficient because a consumer needs AN identity to be brokered to,
// not THIS one. Reach comes from the credential's owner, not from the agent id, so a
// fresh id reaches exactly the same tunnels. Nothing else about a consumer is
// identity-dependent: it exports no tunnels, so it has no assignment to inherit, and it
// holds no attachment for anything to be brokered through.
//
// The daemon's own consuming, which does need a listener to outlive a command, is the
// export directory -- see internal/client/export.go.
// connect signs in for one short-lived command (list, export, connect). It is
// ephemeral: a permanent identity per run would leave a client row behind every time,
// and reusing the daemon's would displace the running daemon.
func connect(ctx context.Context, cfg config.ClientConfig) (*molesdk.Client, error) {
	return molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  cfg.TowerURL,
		Authorize: clientAuthorizer(cfg),
		Name:      cfg.Name,
		Ephemeral: true,
	})
}

func newClientListCmd() *cobra.Command {
	var query string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List tunnels the client is allowed to access",
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&query, "q", "", "optional name filter")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := context.Background()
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
			fmt.Printf("%s\t%s\t[%s]\t(client %s)\n", t.ID, t.Name, t.Mode, t.ClientID)
		}
		return nil
	}
	return cmd
}

func newClientExportCmd() *cobra.Command {
	var (
		uds string
		tcp string
	)
	cmd := &cobra.Command{
		Use:   "export <tunnel-id>",
		Short: "Export a reachable tunnel to a local UDS or TCP listener",
		Args:  cobra.ExactArgs(1),
	}
	resolve := clientFlags(cmd)
	cmd.Flags().StringVar(&uds, "uds", "", "export to a Unix domain socket at this path")
	cmd.Flags().StringVar(&tcp, "tcp", "", "export to a TCP listener at this address (e.g. 127.0.0.1:15432)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if (uds == "") == (tcp == "") {
			return fmt.Errorf("exactly one of --uds or --tcp must be set")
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

		ln, desc, err := openExportListener(uds, tcp)
		if err != nil {
			return err
		}
		defer ln.Close()

		tunnelID := args[0]
		fmt.Printf("exporting tunnel %s on %s\n", tunnelID, desc)
		exp := c.Export(ctx, tunnelID, ln)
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

		pipe(ctx, conn, os.Stdin, os.Stdout)
		return nil
	}
	return cmd
}

// pipe carries in to conn and conn to out until the far end closes or ctx ends.
//
// The end of in does not end it: `printf 'GET / ...' | mole connect` sends its whole
// request at once, and quitting then dropped the response. A stream that can half-close
// is told no more is coming; a blocking read of in is never waited on, since it does not
// unblock when the far end closes.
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

// openExportListener opens the requested UDS or TCP listener.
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
