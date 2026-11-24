package cli

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
	trafficstore "github.com/PacketStream-LLC/mole/pkg/tower/traffic"
	"github.com/spf13/cobra"
)

func newTowerCmd() *cobra.Command {
	var (
		cfgPath        string
		listen         string
		database       string
		bootstrapToken string
		authProvider   string
		corsOrigins    []string
		externalURL    string
		ephemeral      time.Duration
		disableRelay   bool
		proxyProtocol  bool
		trustedProxies []string
		proxyHeader    string
		traffic        config.TrafficConfig
	)
	cmd := &cobra.Command{
		Use:   "tower",
		Short: "Run the control-plane orchestration server",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := config.DefaultTower()
			if err := config.LoadRole(cfgPath, config.TowerConfigPaths(), &cfg); err != nil {
				return err
			}
			// Explicit flags override file/env values.
			if cmd.Flags().Changed("listen") {
				cfg.Listen = listen
			}
			if cmd.Flags().Changed("database") {
				cfg.Database = database
			}
			if cmd.Flags().Changed("bootstrap-token") {
				cfg.BootstrapToken = bootstrapToken
			}
			if cmd.Flags().Changed("auth-provider") {
				cfg.AuthProvider = authProvider
			}
			if cmd.Flags().Changed("cors-origin") {
				cfg.CORSOrigins = corsOrigins
			}
			if cmd.Flags().Changed("external-url") {
				cfg.ExternalURL = externalURL
			}
			if cmd.Flags().Changed("ephemeral") {
				cfg.Ephemeral = config.Duration(ephemeral)
			}
			overrideBool(cmd, "disable-relay", disableRelay, &cfg.DisableRelay)
			overrideBool(cmd, "proxy-protocol", proxyProtocol, &cfg.ProxyProtocol)
			overrideStrings(cmd, "trusted-proxy", trustedProxies, &cfg.TrustedProxies)
			overrideString(cmd, "proxy-header", proxyHeader, &cfg.ProxyHeader)
			overrideString(cmd, "traffic-backend", traffic.Backend, &cfg.Traffic.Backend)
			overrideStrings(cmd, "traffic-kafka-broker", traffic.Kafka.Brokers, &cfg.Traffic.Kafka.Brokers)
			overrideString(cmd, "traffic-kafka-topic", traffic.Kafka.Topic, &cfg.Traffic.Kafka.Topic)
			srv, err := tower.New(cfg)
			if err != nil {
				return err
			}
			fmt.Printf("mole tower listening on %s (db=%s, auth=%s)\n", cfg.Listen, cfg.Database, srv.Provider())
			return srv.Listen()
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.TowerConfigFile))
	cmd.Flags().StringVar(&listen, "listen", ":8080", "address to listen on")
	cmd.Flags().StringVar(&database, "database", "mole-tower.db",
		"database DSN: a path for SQLite, or postgres://... / mysql://... for a server engine")
	cmd.Flags().StringVar(&bootstrapToken, "bootstrap-token", "",
		"seed a default \"admin\" token on startup, for provisioning and management")
	cmd.Flags().StringVar(&externalURL, "external-url", "",
		"the URL agents reach this tower at, e.g. https://tower.example.com; a bind address cannot be discovered")
	cmd.Flags().DurationVar(&ephemeral, "ephemeral", config.DefaultEphemeral.Duration(),
		"how long an ephemeral client survives without renewing, e.g. 30m; 0 disables reaping")
	cmd.Flags().BoolVar(&disableRelay, "disable-relay", false,
		"refuse the relayed path: relayed tunnels stop being brokered and \"direct\" ones lose their fallback")
	cmd.Flags().StringVar(&traffic.Backend, "traffic-backend", "",
		"where relayed-traffic statistics go: \"gorm\" (the tower database, default), \"kafka\" or \"off\"")
	cmd.Flags().StringSliceVar(&traffic.Kafka.Brokers, "traffic-kafka-broker", nil,
		"Kafka broker for the kafka traffic backend (repeatable)")
	cmd.Flags().StringVar(&traffic.Kafka.Topic, "traffic-kafka-topic", "",
		"Kafka topic for the kafka traffic backend (default \""+trafficstore.DefaultKafkaTopic+"\")")
	cmd.Flags().StringVar(&authProvider, "auth-provider", "", "auth provider name (default \"local\"); must be compiled in")
	cmd.Flags().BoolVar(&proxyProtocol, "proxy-protocol", false,
		"require a PROXY protocol header (v1 or v2) on every connection, from an L4 load balancer in front")
	cmd.Flags().StringSliceVar(&trustedProxies, "trusted-proxy", nil,
		"IP or CIDR of a proxy in front whose X-Forwarded-For is believed (repeatable)")
	cmd.Flags().StringVar(&proxyHeader, "proxy-header", "",
		"header trusted proxies name the client in (default X-Forwarded-For; CF-Connecting-IP behind Cloudflare)")
	cmd.Flags().StringSliceVar(&corsOrigins, "cors-origin", nil, "browser origin allowed to call the API (repeatable; required for the admin UI)")
	cmd.AddCommand(newTowerOpenAPICmd())
	cmd.AddCommand(newTowerClickHouseProvisionCmd())
	return cmd
}

// newTowerClickHouseProvisionCmd applies the ClickHouse schema the kafka traffic
// backend feeds.
func newTowerClickHouseProvisionCmd() *cobra.Command {
	var (
		cfgPath     string
		cluster     string
		database    string
		localSuffix string
		dryRun      bool
		drop        bool
		teardown    bool
		purge       bool
		host        string
	)
	cmd := &cobra.Command{
		Use:   "clickhouse-provision",
		Short: "Provision ClickHouse Kafka-engine ingest for relayed traffic",
		Long: `Provision the ClickHouse Kafka-engine ingest for relayed traffic by applying
the generated DDL to ClickHouse. Use --dry-run to print the DDL instead without
touching ClickHouse.

It emits, all ON CLUSTER:
  - relay_traffic_local, relay_traffic_1m_local   Replicated(Summing)MergeTree storage
  - relay_traffic, relay_traffic_1m               Distributed tables for reads
  - relay_traffic_queue_local                     ENGINE = Kafka consumer
  - relay_traffic_mv_local, relay_traffic_1m_mv_local   materialized views

Configuration is read from traffic.kafka and traffic.clickhouse.

Examples:
  # Apply the full provisioning DDL to ClickHouse
  mole-server tower clickhouse-provision

  # Print the DDL without applying it
  mole-server tower clickhouse-provision --dry-run

  # Recreate everything (DROP + CREATE)
  mole-server tower clickhouse-provision --drop

  # Stop ingestion: drop the queue table and views (keeps data)
  mole-server tower clickhouse-provision --teardown

  # Clear everything including the storage + Distributed tables (DESTROYS DATA)
  mole-server tower clickhouse-provision --teardown --purge --dry-run
  mole-server tower clickhouse-provision --teardown --purge`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if purge && !teardown {
				return fmt.Errorf("--purge requires --teardown")
			}
			cfg := config.DefaultTower()
			if err := config.LoadRole(cfgPath, config.TowerConfigPaths(), &cfg); err != nil {
				return err
			}
			ch := cfg.Traffic.ClickHouse

			gen := trafficstore.NewClickHouseDDLGenerator()
			gen.Cluster = ch.Cluster
			if cmd.Flags().Changed("cluster") {
				gen.Cluster = cluster
			}
			if gen.Cluster == "" {
				gen.Cluster = config.DefaultTrafficClickHouseCluster
			}
			gen.Database = ch.Database
			if cmd.Flags().Changed("database") {
				gen.Database = database
			}
			if gen.Database == "" {
				gen.Database = config.DefaultTrafficClickHouseDatabase
			}
			gen.LocalSuffix = localSuffix
			gen.Brokers = strings.Join(cfg.Traffic.Kafka.Brokers, ",")
			if cfg.Traffic.Kafka.Topic != "" {
				gen.Topic = cfg.Traffic.Kafka.Topic
			}
			gen.DropTables = drop

			var ddl string
			if teardown {
				ddl = gen.GenerateTeardown(purge)
			} else {
				ddl = gen.GenerateProvisionAll()
			}

			if dryRun {
				fmt.Fprint(cmd.OutOrStdout(), ddl)
				return nil
			}

			target := ""
			if cmd.Flags().Changed("clickhouse-host") && host != "" {
				target = normalizeHTTPHost(host)
			} else if len(ch.Hosts) > 0 {
				target = normalizeHTTPHost(ch.Hosts[0])
			}
			if target == "" {
				return fmt.Errorf("no ClickHouse host (set traffic.clickhouse.hosts or --clickhouse-host)")
			}
			return applyClickHouseDDL(cmd.OutOrStdout(), target, ch.User, ch.Password, trafficstore.SplitStatements(ddl))
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.TowerConfigFile))
	f.StringVar(&cluster, "cluster", "", "ClickHouse cluster name (overrides config)")
	f.StringVar(&database, "database", "", "ClickHouse database name (overrides config)")
	f.StringVar(&localSuffix, "local-suffix", "_local", "Suffix for local tables")
	f.BoolVar(&dryRun, "dry-run", false, "Print the DDL instead of applying it to ClickHouse")
	f.BoolVar(&drop, "drop", false, "Include DROP statements before each CREATE (recreate)")
	f.BoolVar(&teardown, "teardown", false, "Drop the queue table and materialized views (stop ingestion); keeps storage/Distributed data unless --purge")
	f.BoolVar(&purge, "purge", false, "With --teardown, also drop the _local storage and Distributed tables (DESTROYS DATA)")
	f.StringVar(&host, "clickhouse-host", "", "ClickHouse HTTP host to apply to (default: first traffic.clickhouse.hosts)")
	return cmd
}

func normalizeHTTPHost(h string) string {
	h = strings.TrimSpace(h)
	h = strings.TrimPrefix(h, "jdbc:clickhouse://")
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "http://" + h
	}
	return strings.TrimRight(h, "/")
}

func applyClickHouseDDL(out io.Writer, host, user, pass string, stmts []string) error {
	client := &http.Client{Timeout: 60 * time.Second}

	fmt.Fprintf(out, "Applying %d statements to %s\n\n", len(stmts), host)
	for i, stmt := range stmts {
		fmt.Fprintf(out, "[%d/%d] %s\n", i+1, len(stmts), firstLine(stmt))

		req, err := http.NewRequest(http.MethodPost, host+"/", strings.NewReader(stmt))
		if err != nil {
			return fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Content-Type", "text/plain")
		if user != "" {
			req.Header.Set("X-ClickHouse-User", user)
		}
		if pass != "" {
			req.Header.Set("X-ClickHouse-Key", pass)
		}

		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("statement %d failed: %w", i+1, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("statement %d failed (%s): %s\n--- SQL ---\n%s",
				i+1, resp.Status, strings.TrimSpace(string(body)), stmt)
		}
	}

	fmt.Fprintln(out, "\n✅ Provisioning applied successfully")
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx]) + " ..."
	}
	return s
}

// newTowerOpenAPICmd prints the tower's OpenAPI document.
//
// The admin UI generates its API types from this, so the schema it codes against
// is the one the server actually serves. Dumping it from the binary means codegen
// needs no running tower and no database.
func newTowerOpenAPICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "openapi",
		Short: "Print the tower's OpenAPI 3.1 document as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			spec, err := tower.OpenAPI()
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(append(spec, '\n'))
			return err
		},
	}
}
