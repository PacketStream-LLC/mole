package cli

import (
	"context"
	"fmt"

	"github.com/PacketStream-LLC/mole/internal/server"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/spf13/cobra"
)

func newServerCmd() *cobra.Command {
	var (
		cfgPath      string
		flags        config.ServerConfig
		allowIngress bool
	)
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run a server (reaches all tunnels across every owner)",
		Long: "Run a server.\n\n" +
			"Every option below can also be set in a config file or by environment " +
			"variable (MOLE_SERVER_*), so no flags are required. Flags win over the " +
			"environment, which wins over the file.\n\n" +
			"The config file is searched for nearest first: the working directory, then " +
			"the user's config directory, then " + config.SystemConfigDir + ", which is " +
			"where a daemon's belongs. Set " + config.ConfigDirEnv + " to use somewhere " +
			"else instead.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := config.DefaultServer()
			if err := config.LoadRole(cfgPath, config.ServerConfigPaths(), &cfg); err != nil {
				return err
			}
			// Flags override whatever the file and environment supplied, but only when
			// actually passed -- see override.go.
			overrideString(cmd, "tower", flags.TowerURL, &cfg.TowerURL)
			overrideString(cmd, "token", flags.Token, &cfg.Token)
			overrideString(cmd, "name", flags.Name, &cfg.Name)
			overrideString(cmd, "ws-listen", flags.WSListen, &cfg.WSListen)
			overrideString(cmd, "ws-advertise-url", flags.WSAdvertiseURL, &cfg.WSAdvertiseURL)
			overrideString(cmd, "tcp-listen", flags.TCPListen, &cfg.TCPListen)
			overrideBool(cmd, "tcp-proxy-protocol", flags.TCPProxyProtocol, &cfg.TCPProxyProtocol)
			overrideBool(cmd, "ws-proxy-protocol", flags.WSProxyProtocol, &cfg.WSProxyProtocol)
			overrideStrings(cmd, "trusted-proxy", flags.TrustedProxies, &cfg.TrustedProxies)
			overrideString(cmd, "proxy-header", flags.ProxyHeader, &cfg.ProxyHeader)
			overrideOptionalBool(cmd, "allow-ingress", allowIngress, &cfg.AllowIngress)
			overrideBool(cmd, "disable-webrtc", flags.DisableWebRTC, &cfg.DisableWebRTC)
			overrideString(cmd, "public-ip-override", flags.PublicIPOverride, &cfg.PublicIPOverride)
			overrideStrings(cmd, "ice-server", flags.ICEServers, &cfg.ICEServers)
			overrideBool(cmd, "disable-webrtc-peer", flags.WebRTC.Peer.Disable, &cfg.WebRTC.Peer.Disable)
			overrideBool(cmd, "disable-webrtc-client", flags.WebRTC.Client.Disable, &cfg.WebRTC.Client.Disable)
			overrideStrings(cmd, "webrtc-peer-bind", flags.WebRTC.Peer.Bind, &cfg.WebRTC.Peer.Bind)
			overrideStrings(cmd, "webrtc-client-bind", flags.WebRTC.Client.Bind, &cfg.WebRTC.Client.Bind)
			overrideBool(cmd, "auto-export", flags.AutoExport, &cfg.AutoExport)
			overrideString(cmd, "export-dir", flags.ExportDir, &cfg.ExportDir)

			ctx, cancel := signalContext()
			defer cancel()

			n, err := configuredServer(cfg)
			if err != nil {
				return err
			}
			fmt.Printf("mole server starting (tower=%s)\n", cfg.TowerURL)
			if cfg.ExportsEnabled() {
				fmt.Printf("exporting reachable tunnels as sockets in %s\n", serverExportDirOf(cfg))
			}
			return n.Run(ctx)
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ServerConfigFile))
	cmd.Flags().StringVar(&flags.TowerURL, "tower", "", "tower base URL")
	cmd.Flags().StringVar(&flags.Token, "token", "", "authentication token")
	cmd.Flags().StringVar(&flags.Name, "name", "", "server name")
	cmd.Flags().StringVar(&flags.WSListen, "ws-listen", "",
		"websocket tunnel listen address (host:port); empty disables it")
	cmd.Flags().StringVar(&flags.WSAdvertiseURL, "ws-advertise-url", "",
		"public ws:// or wss:// URL advertised for the websocket listener")
	cmd.Flags().StringVar(&flags.TCPListen, "tcp-listen", "",
		"raw TCP tunnel listen address (host:port); needs its own port, empty disables it")
	cmd.Flags().BoolVar(&flags.TCPProxyProtocol, "tcp-proxy-protocol", false,
		"require a PROXY protocol header (v1 or v2) on the tcp listener, from an L4 load balancer in front")
	cmd.Flags().BoolVar(&flags.WSProxyProtocol, "ws-proxy-protocol", false,
		"require a PROXY protocol header (v1 or v2) on the websocket listener, from an L4 load balancer in front")
	cmd.Flags().StringSliceVar(&flags.TrustedProxies, "trusted-proxy", nil,
		"IP or CIDR of a proxy in front of the websocket listener whose X-Forwarded-For is believed (repeatable)")
	cmd.Flags().StringVar(&flags.ProxyHeader, "proxy-header", "",
		"header trusted proxies name the client in (default X-Forwarded-For; CF-Connecting-IP behind Cloudflare)")
	cmd.Flags().BoolVar(&flags.DisableWebRTC, "disable-webrtc", false,
		"close the WebRTC transport to servers and clients alike, which is otherwise open. It needs no configuration "+
			"(it binds no port) and reaches peers the other transports cannot")
	cmd.Flags().StringVar(&flags.PublicIPOverride, "public-ip-override", "",
		"routable host or IP consumers dial to reach this server (bare host, no port). "+
			"Required when a listen address binds a wildcard")
	cmd.Flags().StringSliceVar(&flags.ICEServers, "ice-server", nil,
		"STUN/TURN URL for WebRTC (repeatable); TURN takes turn:user:pass@host:port")
	cmd.Flags().BoolVar(&allowIngress, "allow-ingress", true,
		"let clients come into the mesh through this server; false makes it an internal "+
			"mesh hop only other servers reach")
	cmd.Flags().BoolVar(&flags.WebRTC.Peer.Disable, "disable-webrtc-peer", false,
		"stop meeting other servers over WebRTC; they mesh over websocket or tcp instead")
	cmd.Flags().BoolVar(&flags.WebRTC.Client.Disable, "disable-webrtc-client", false,
		"stop clients reaching this server over WebRTC, while other servers still can")
	cmd.Flags().StringSliceVar(&flags.WebRTC.Peer.Bind, "webrtc-peer-bind", nil,
		"local IP WebRTC uses with other servers (repeatable); empty discovers on every address")
	cmd.Flags().StringSliceVar(&flags.WebRTC.Client.Bind, "webrtc-client-bind", nil,
		"local IP WebRTC uses with clients (repeatable); empty discovers on every address")
	cmd.Flags().StringVar(&flags.ExportDir, "export-dir", "",
		"expose every reachable tunnel as a Unix socket in this directory, named "+
			"<tunnel-id>.sock. Setting it is what enables exporting")
	cmd.Flags().BoolVar(&flags.AutoExport, "auto-export", false,
		"export reachable tunnels into the default directory ("+
			config.DefaultServerExportDir()+"); unnecessary if --export-dir is set")

	cmd.AddCommand(newServerExportCmd())
	cmd.AddCommand(newServerListCmd())
	cmd.AddCommand(newServerMaintenanceCmd())
	return cmd
}

func newServerMaintenanceCmd() *cobra.Command {
	var off bool
	cmd := &cobra.Command{
		Use:   "maintenance <server-id>",
		Short: "Hold a server out of service and evict the clients attached to it (admin)",
		Long: "Put a server into maintenance: the tower stops offering it, and every exporting " +
			"client attached to it is evicted so it re-attaches to another server. The server " +
			"stays out of service across reconnects until --off is given. Requires an admin token.",
		Args: cobra.ExactArgs(1),
	}
	resolve := serverFlags(cmd)
	cmd.Flags().BoolVar(&off, "off", false, "return the server to service")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		rest := towerclient.NewREST(cfg.TowerURL, auth.BearerAuthorizer(cfg.Token))
		resp, err := rest.SetServerMaintenance(cmd.Context(), args[0], !off)
		if err != nil {
			return err
		}
		if !resp.Maintenance {
			fmt.Fprintf(cmd.OutOrStdout(), "server %s is back in service\n", resp.ServerID)
			return nil
		}
		fmt.Fprintf(cmd.OutOrStdout(), "server %s is in maintenance; evicted %d attached clients\n",
			resp.ServerID, resp.EvictedClients)
		return nil
	}
	return cmd
}

func configuredServer(cfg config.ServerConfig) (*server.Server, error) {
	if cfg.Token != "" {
		return server.New(cfg), nil
	}
	authorize, err := serverOAuthAuthorizer(cfg)
	if err != nil {
		return nil, err
	}
	if authorize == nil {
		return server.New(cfg), nil
	}
	return server.NewWithAuthorizer(cfg, authorize), nil
}

func serverOAuthAuthorizer(cfg config.ServerConfig) (auth.AuthorizeHook, error) {
	authorize, err := auth.ClientCredentialsAuthorizer(auth.ClientCredentials{
		TokenURL:     cfg.OAuthTokenURL,
		ClientID:     cfg.OAuthClientID,
		ClientSecret: cfg.OAuthClientSecret,
		Audience:     cfg.OAuthAudience,
	})
	if err != nil {
		return nil, fmt.Errorf("server %w", err)
	}
	return authorize, nil
}

// serverExportDirOf reports where this server will put its export sockets, so the
// startup line names the directory rather than leaving an operator to infer the default.
func serverExportDirOf(cfg config.ServerConfig) string {
	if cfg.ExportDir != "" {
		return cfg.ExportDir
	}
	return config.DefaultServerExportDir()
}

// serverFlags registers the shared --config/--tower/--token flags and returns a
// resolver that loads config and applies flag overrides.
func serverFlags(cmd *cobra.Command) func() (config.ServerConfig, error) {
	var (
		cfgPath  string
		towerURL string
		token    string
	)
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ServerConfigFile))
	cmd.Flags().StringVar(&towerURL, "tower", "", "tower base URL")
	cmd.Flags().StringVar(&token, "token", "", "authentication token")
	return func() (config.ServerConfig, error) {
		cfg := config.DefaultServer()
		if err := config.LoadRole(cfgPath, config.ServerConfigPaths(), &cfg); err != nil {
			return cfg, err
		}
		if cmd.Flags().Changed("tower") {
			cfg.TowerURL = towerURL
		}
		if cmd.Flags().Changed("token") {
			cfg.Token = token
		}
		return cfg, nil
	}
}

// connectServer opens a molesdk client signed in as a server (global reach).
func connectServer(ctx context.Context, cfg config.ServerConfig) (*molesdk.Client, error) {
	return molesdk.Connect(ctx, molesdk.Options{
		TowerURL:  cfg.TowerURL,
		Token:     cfg.Token,
		Name:      cfg.Name,
		StateFile: cfg.StateFile,
		Role:      molesdk.RoleServer,
	})
}

func newServerExportCmd() *cobra.Command {
	var (
		uds string
		tcp string
	)
	cmd := &cobra.Command{
		Use:   "export <tunnel-id>",
		Short: "Export any reachable tunnel to a local UDS or TCP listener",
		Args:  cobra.ExactArgs(1),
	}
	resolve := serverFlags(cmd)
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

		c, err := connectServer(ctx, cfg)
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

		<-ctx.Done()
		return nil
	}
	return cmd
}

func newServerListCmd() *cobra.Command {
	var query string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all tunnels reachable across every owner",
	}
	resolve := serverFlags(cmd)
	cmd.Flags().StringVar(&query, "q", "", "optional name filter")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := context.Background()
		c, err := connectServer(ctx, cfg)
		if err != nil {
			return err
		}
		defer c.Close()

		tunnels, err := c.ListTunnels(ctx, query)
		if err != nil {
			return err
		}
		if len(tunnels) == 0 {
			fmt.Println("no reachable tunnels")
			return nil
		}
		for _, t := range tunnels {
			fmt.Printf("%s\t%s\t[%s]\t(client %s)\n", t.ID, t.Name, t.Mode, t.ClientID)
		}
		return nil
	}
	return cmd
}
