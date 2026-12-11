// Package config defines the configuration of the mole tower, client and server
// roles. Each is read from a JSON file and overridden by environment variables.
//
// Only a server listens. A client only dials out, so ClientConfig has no listen
// address.
package config

import (
	"path/filepath"
	"time"
)

// TowerConfig configures the tower, the control plane.
type TowerConfig struct {
	// Listen is the bind address for the REST API and the agent RPC websockets, e.g.
	// ":8080".
	Listen string `json:"listen" env:"MOLE_TOWER_LISTEN"`
	// ProxyProtocol requires a PROXY protocol header (v1 or v2) on every connection, for
	// a tower behind an L4 load balancer. Requests then report the client it names.
	ProxyProtocol bool `json:"proxy_protocol,omitempty" env:"MOLE_TOWER_PROXY_PROTOCOL"`
	// TrustedProxies are the proxies (IPs or CIDRs) whose X-Forwarded-For is believed
	// for the client's address, e.g. an ingress gateway's pod network. Empty believes
	// no one.
	TrustedProxies []string `json:"trusted_proxies,omitempty" env:"MOLE_TOWER_TRUSTED_PROXIES"`
	// ProxyHeader is the header a trusted proxy names the client in. Empty uses
	// X-Forwarded-For; behind Cloudflare it is CF-Connecting-IP.
	ProxyHeader string `json:"proxy_header,omitempty" env:"MOLE_TOWER_PROXY_HEADER"`
	// Database is the DSN of the tower's store. The scheme picks the engine, and a bare
	// path is SQLite, the default:
	//
	//	/data/mole-tower.db                        SQLite
	//	postgres://user:pass@host:5432/mole        PostgreSQL
	//	mysql://user:pass@host:3306/mole           MySQL or MariaDB
	Database string `json:"database" env:"MOLE_TOWER_DATABASE"`
	// BootstrapToken, when set, is inserted on startup as an admin token, so an operator
	// can mint credentials on a fresh tower. Agents get their own: `mole-server tokens
	// add` for a server, `mole login` for a client.
	BootstrapToken string `json:"bootstrap_token" env:"MOLE_TOWER_BOOTSTRAP_TOKEN"`
	// AuthProvider names the auth provider to use. Empty selects the built-in "local".
	// Others must be compiled in, which build tags control.
	AuthProvider string `json:"auth_provider" env:"MOLE_TOWER_AUTH_PROVIDER"`
	// CORSOrigins lists the browser origins allowed to call the API, for the admin UI.
	// Empty disables CORS. "*" is rejected because the endpoints are credentialed.
	CORSOrigins []string `json:"cors_origins" env:"MOLE_TOWER_CORS_ORIGINS"`
	// ExternalURL is the address agents and operators reach this tower at, e.g.
	// "https://tower.example.com". It is what `mole login --tower` is given. Empty falls
	// back to the origin the browser loaded the UI from.
	ExternalURL string `json:"external_url" env:"MOLE_TOWER_EXTERNAL_URL"`
	// ConsoleURL is where people manage their tunnels in a browser when that is not this
	// tower's own console, e.g. a product's portal. The clients open it instead. Empty
	// points them at the tower's console, when the binary carries one.
	ConsoleURL string `json:"console_url,omitempty" env:"MOLE_TOWER_CONSOLE_URL"`
	// BootstrapAdmin and BootstrapAdminPassword seed an admin account for the "local"
	// provider on first run. An existing account is left untouched. Prefer `mole-server
	// users add` afterwards: a password in config or the environment is easier to leak.
	BootstrapAdmin         string `json:"bootstrap_admin" env:"MOLE_TOWER_BOOTSTRAP_ADMIN"`
	BootstrapAdminPassword string `json:"bootstrap_admin_password" env:"MOLE_TOWER_BOOTSTRAP_ADMIN_PASSWORD"`
	// Ephemeral is how long an ephemeral client survives without renewing its lease
	// before the tower deletes it, e.g. "30m" or "2h". Defaults to DefaultEphemeral.
	// Zero disables reaping.
	Ephemeral Duration `json:"ephemeral" env:"MOLE_TOWER_EPHEMERAL"`
	// Rebalance is how often the tower evens out exporting clients across servers, and
	// how long a newly selectable server must stay up before it is given any. Defaults
	// to DefaultRebalance. Zero disables it, and clients stay where they attached.
	Rebalance Duration `json:"rebalance" env:"MOLE_TOWER_REBALANCE"`
	// ServerGrace is how long an ephemeral server may stay disconnected before the tower
	// removes it, so one riding out a network drop or a tower restart keeps its identity.
	// Defaults to DefaultServerGrace. Zero leaves dead ones to an operator.
	ServerGrace Duration `json:"server_grace" env:"MOLE_TOWER_SERVER_GRACE"`
	// DisableRelay refuses the relayed path for every tunnel this tower brokers. Relayed
	// tunnels are denied rather than moved to the direct path, which would disclose the
	// peers' addresses to each other. "direct" tunnels lose their fallback.
	DisableRelay bool `json:"disable_relay,omitempty" env:"MOLE_TOWER_DISABLE_RELAY"`
	// Traffic configures where the tower keeps relayed-traffic statistics.
	Traffic TrafficConfig `json:"traffic"`
	// Valkey, when set, lets several towers serve one deployment.
	Valkey ValkeyConfig `json:"valkey"`
	// ClientAuth is how mole clients sign in, served at /v1/client-auth/methods. The
	// auth provider signs in the web UI.
	ClientAuth ClientAuthConfig `json:"client_auth"`
}

// ClientAuthConfig is the public OAuth2 client mole clients sign in with, using PKCE
// and a loopback redirect. Without it they are offered no OAuth2 sign-in.
type ClientAuthConfig struct {
	ClientID string `json:"client_id,omitempty" env:"MOLE_TOWER_CLIENT_AUTH_CLIENT_ID"`
	// Issuer and Scopes default to those of the auth provider's OAuth2 sign-in.
	Issuer string   `json:"issuer,omitempty" env:"MOLE_TOWER_CLIENT_AUTH_ISSUER"`
	Scopes []string `json:"scopes,omitempty" env:"MOLE_TOWER_CLIENT_AUTH_SCOPES"`
}

// ValkeyConfig is the valkey (or Redis) the towers of one deployment share to see
// and reach each other's agents.
type ValkeyConfig struct {
	// InitAddress lists the nodes to start from; a cluster is discovered from them.
	// Empty runs the tower on its own.
	InitAddress []string `json:"init_address,omitempty" env:"MOLE_TOWER_VALKEY_INIT_ADDRESS"`
	Username    string   `json:"username,omitempty" env:"MOLE_TOWER_VALKEY_USERNAME"`
	Password    string   `json:"password,omitempty" env:"MOLE_TOWER_VALKEY_PASSWORD"`
	// KeyPrefix separates deployments sharing one valkey, such as dev and prod. It
	// defaults to "mole".
	KeyPrefix string `json:"key_prefix,omitempty" env:"MOLE_TOWER_VALKEY_KEY_PREFIX"`
}

// DefaultValkeyKeyPrefix prefixes every key and channel the towers share.
const DefaultValkeyKeyPrefix = "mole"

// ServerWebRTCConfig configures the server's two kinds of WebRTC peer.
type ServerWebRTCConfig struct {
	// Peer is server <-> server: a session forwarded to, or from, another server.
	Peer WebRTCPeerConfig `json:"peer"`
	// Client is server <-> client: exporters and consumers dialing this server.
	Client WebRTCClientConfig `json:"client"`
}

// WebRTCPeerConfig configures WebRTC with other servers.
type WebRTCPeerConfig struct {
	// Disable stops this server forwarding to, or being forwarded to by, another
	// server over WebRTC. Servers then mesh only over websocket or TCP.
	Disable bool `json:"disable,omitempty" env:"MOLE_SERVER_WEBRTC_PEER_DISABLE"`
	// Bind lists the local IPs ICE gathers candidates on. Empty uses every address.
	// Each must be assigned to this host, or the server refuses to start.
	Bind []string `json:"bind,omitempty" env:"MOLE_SERVER_WEBRTC_PEER_BIND"`
}

// WebRTCClientConfig configures WebRTC with clients.
type WebRTCClientConfig struct {
	// Disable stops clients reaching this server over WebRTC, for an internal mesh hop
	// or a server whose clients should use websocket or TCP.
	Disable bool `json:"disable,omitempty" env:"MOLE_SERVER_WEBRTC_CLIENT_DISABLE"`
	// Bind is as WebRTCPeerConfig.Bind, for clients.
	Bind []string `json:"bind,omitempty" env:"MOLE_SERVER_WEBRTC_CLIENT_BIND"`
}

// IngressAllowed reports whether clients may come into the mesh through this server.
// Unset allows it.
func (c ServerConfig) IngressAllowed() bool { return c.AllowIngress == nil || *c.AllowIngress }

// WebRTCPeerEnabled reports whether this server meets other servers over WebRTC.
func (c ServerConfig) WebRTCPeerEnabled() bool { return !c.DisableWebRTC && !c.WebRTC.Peer.Disable }

// WebRTCClientEnabled reports whether clients may reach this server over WebRTC.
func (c ServerConfig) WebRTCClientEnabled() bool {
	return !c.DisableWebRTC && !c.WebRTC.Client.Disable
}

// Traffic backends.
const (
	// TrafficBackendGORM keeps per-minute traffic in the tower's own database. It is
	// the default.
	TrafficBackendGORM = "gorm"
	// TrafficBackendKafka streams traffic to Kafka for ClickHouse to ingest and answer
	// queries.
	TrafficBackendKafka = "kafka"
	// TrafficBackendOff discards traffic reports.
	TrafficBackendOff = "off"
)

// TrafficConfig configures relayed-traffic statistics. The gorm backend costs a row
// per relayed session per minute, so a busy deployment uses kafka.
type TrafficConfig struct {
	// Backend is "gorm" (the default), "kafka" or "off".
	Backend string `json:"backend,omitempty" env:"MOLE_TOWER_TRAFFIC_BACKEND"`
	// Retention is how long the gorm backend keeps per-minute rows. Zero uses
	// DefaultTrafficRetention. The kafka backend leaves retention to ClickHouse's TTLs.
	Retention Duration `json:"retention,omitempty" env:"MOLE_TOWER_TRAFFIC_RETENTION"`
	// RelayQuotaGiB caps the relayed traffic each owner may use per calendar month
	// (UTC), in GiB, counted on the leg the consumer reached. Once it is used up new
	// relayed sessions are refused; peer-to-peer ones are not. Zero is no quota. It needs
	// traffic this tower can query back.
	RelayQuotaGiB uint64             `json:"relay_quota_gib,omitempty" env:"MOLE_TOWER_TRAFFIC_RELAY_QUOTA_GIB"`
	Kafka         TrafficKafkaConfig `json:"kafka"`
	// ClickHouse is where a kafka-backed tower reads traffic back from, and where
	// `tower clickhouse-provision` builds the schema. Without hosts traffic is still
	// streamed but cannot be queried.
	ClickHouse TrafficClickHouseConfig `json:"clickhouse"`
}

// TrafficClickHouseConfig holds the ClickHouse connection.
type TrafficClickHouseConfig struct {
	// Hosts are ClickHouse HTTP endpoints, e.g. ["10.0.0.1:8123", "10.0.0.2:8123"].
	Hosts []string `json:"hosts,omitempty" env:"MOLE_TOWER_TRAFFIC_CLICKHOUSE_HOSTS"`
	// Database holds the schema. Empty uses DefaultTrafficClickHouseDatabase.
	Database string `json:"database,omitempty" env:"MOLE_TOWER_TRAFFIC_CLICKHOUSE_DATABASE"`
	// Cluster is the cluster the schema is provisioned across. Empty uses
	// DefaultTrafficClickHouseCluster.
	Cluster  string `json:"cluster,omitempty" env:"MOLE_TOWER_TRAFFIC_CLICKHOUSE_CLUSTER"`
	User     string `json:"user,omitempty" env:"MOLE_TOWER_TRAFFIC_CLICKHOUSE_USER"`
	Password string `json:"password,omitempty" env:"MOLE_TOWER_TRAFFIC_CLICKHOUSE_PASSWORD"`
}

// Defaults for the ClickHouse traffic schema.
const (
	DefaultTrafficClickHouseDatabase = "mole"
	DefaultTrafficClickHouseCluster  = "cluster_1S_2R"
)

// TrafficKafkaConfig is the producer the kafka traffic backend writes with.
type TrafficKafkaConfig struct {
	Brokers []string `json:"brokers,omitempty" env:"MOLE_TOWER_TRAFFIC_KAFKA_BROKERS"`
	// Topic defaults to "mole-relay-traffic".
	Topic string `json:"topic,omitempty" env:"MOLE_TOWER_TRAFFIC_KAFKA_TOPIC"`
	TLS   bool   `json:"tls,omitempty" env:"MOLE_TOWER_TRAFFIC_KAFKA_TLS"`
	// SASLMechanism is empty, "plain", "scram-sha-256" or "scram-sha-512".
	SASLMechanism string `json:"sasl_mechanism,omitempty" env:"MOLE_TOWER_TRAFFIC_KAFKA_SASL_MECHANISM"`
	Username      string `json:"username,omitempty" env:"MOLE_TOWER_TRAFFIC_KAFKA_USERNAME"`
	Password      string `json:"password,omitempty" env:"MOLE_TOWER_TRAFFIC_KAFKA_PASSWORD"`
}

// ClientConfig configures a client, the edge role: it signs in to the tower, may
// export local services as tunnels, and connects to tunnels it owns.
type ClientConfig struct {
	TowerURL string `json:"tower_url" env:"MOLE_TOWER_URL"`
	// Token is optional. It overrides the user identity stored by `mole login`, for a
	// token issued out of band.
	Token string `json:"token" env:"MOLE_TOKEN"`
	Name  string `json:"name" env:"MOLE_CLIENT_NAME"`
	// Ephemeral makes this client delete its own identity on a clean shutdown, for one
	// that is not coming back: a one-shot container, a CI job. It persists no state
	// file. A killed client cannot delete itself and leaves its row behind.
	Ephemeral bool `json:"ephemeral,omitempty" env:"MOLE_CLIENT_EPHEMERAL"`
	// StateFile persists the client_id the tower issued, so a restart re-attaches as the
	// same client and keeps its tunnels. Defaults to DefaultClientStatePath. Empty
	// disables persistence.
	StateFile string `json:"state_file" env:"MOLE_CLIENT_STATE_FILE"`
	// DisableWebRTC turns off the peer-to-peer path for tunnels in "direct" mode, which
	// then go through a server. For a deployment that forbids outbound UDP or wants
	// every session on a path it can observe.
	DisableWebRTC bool `json:"disable_webrtc,omitempty" env:"MOLE_CLIENT_DISABLE_WEBRTC"`
	// DisableTrafficReport stops this client telling the tower how much it served peer
	// to peer. Those sessions then show no traffic anywhere but on this machine.
	DisableTrafficReport bool `json:"disable_traffic_report,omitempty" env:"MOLE_CLIENT_DISABLE_TRAFFIC_REPORT"`
	// ICEServers are STUN/TURN URLs for the peer-to-peer path. Empty uses a public
	// STUN server.
	ICEServers []string `json:"ice_servers,omitempty" env:"MOLE_CLIENT_ICE_SERVERS"`
	// AutoExport maintains a Unix socket per reachable tunnel under ExportDir. Setting
	// ExportDir is enough on its own; see ExportsEnabled.
	AutoExport bool `json:"auto_export,omitempty" env:"MOLE_CLIENT_AUTO_EXPORT"`
	// ExportDir is the directory those sockets live in. Naming one enables exporting.
	// Empty uses DefaultClientExportDir.
	ExportDir string `json:"export_dir,omitempty" env:"MOLE_CLIENT_EXPORT_DIR"`
}

// ExportsEnabled reports whether this client exposes the tunnels it can reach as
// Unix sockets. Either AutoExport or ExportDir turns it on.
func (c ClientConfig) ExportsEnabled() bool {
	return c.AutoExport || c.ExportDir != ""
}

// ServerConfig configures a server, the only role that listens. Exporting clients
// and consumers both dial in to it.
type ServerConfig struct {
	TowerURL string `json:"tower_url" env:"MOLE_TOWER_URL"`
	// Token is required and must be an admin token. Mint one per server with
	// `mole-server tokens add --admin` so it can be revoked on its own.
	Token             string `json:"token" env:"MOLE_TOKEN"`
	OAuthTokenURL     string `json:"oauth_token_url,omitempty" env:"MOLE_SERVER_OAUTH_TOKEN_URL"`
	OAuthClientID     string `json:"oauth_client_id,omitempty" env:"MOLE_SERVER_OAUTH_CLIENT_ID"`
	OAuthClientSecret string `json:"oauth_client_secret,omitempty" env:"MOLE_SERVER_OAUTH_CLIENT_SECRET"`
	OAuthAudience     string `json:"oauth_audience,omitempty" env:"MOLE_SERVER_OAUTH_AUDIENCE"`
	Name              string `json:"name" env:"MOLE_SERVER_NAME"`
	// StateFile persists the server_id the tower issued, so it is reused across restarts.
	StateFile string `json:"state_file" env:"MOLE_SERVER_STATE_FILE"`
	// Ephemeral gives this server an identity that lasts one run: it ignores StateFile,
	// registers fresh on every start and deletes its own row once it has drained.
	Ephemeral bool `json:"ephemeral,omitempty" env:"MOLE_SERVER_EPHEMERAL"`
	// WSListen is the websocket bind, "host:port" or ":7100" for all interfaces. Empty
	// leaves it closed. Configuring a listen address is what enables that transport.
	WSListen       string `json:"ws_listen,omitempty" env:"MOLE_SERVER_WS_LISTEN"`
	WSAdvertiseURL string `json:"ws_advertise_url,omitempty" env:"MOLE_SERVER_WS_ADVERTISE_URL"`
	// PeerURL is where other servers reach this one directly, e.g.
	// "ws://10.0.3.7:7100/data". It lets several servers share one WSAdvertiseURL behind
	// a load balancer: a connection meant for another server is forwarded to its PeerURL.
	PeerURL string `json:"peer_url,omitempty" env:"MOLE_SERVER_PEER_URL"`
	// TCPListen is the raw TCP bind. Cheaper than websocket but needs a directly
	// reachable port of its own. Empty leaves it closed.
	TCPListen string `json:"tcp_listen,omitempty" env:"MOLE_SERVER_TCP_LISTEN"`
	// TCPProxyProtocol and WSProxyProtocol require a PROXY protocol header (v1 or v2) on
	// that listener, for one behind an L4 load balancer. The client it names is the one
	// traffic statistics and a tunnel's PROXY header carry.
	TCPProxyProtocol bool `json:"tcp_proxy_protocol,omitempty" env:"MOLE_SERVER_TCP_PROXY_PROTOCOL"`
	WSProxyProtocol  bool `json:"ws_proxy_protocol,omitempty" env:"MOLE_SERVER_WS_PROXY_PROTOCOL"`
	// TrustedProxies are the proxies (IPs or CIDRs) in front of the websocket listener
	// whose X-Forwarded-For is believed for the client's address: an ingress gateway, and
	// the other servers forwarding through a shared public URL. Empty believes no one.
	TrustedProxies []string `json:"trusted_proxies,omitempty" env:"MOLE_SERVER_TRUSTED_PROXIES"`
	// ProxyHeader is the header a trusted proxy names the client in. Empty uses
	// X-Forwarded-For; behind Cloudflare it is CF-Connecting-IP.
	ProxyHeader string `json:"proxy_header,omitempty" env:"MOLE_SERVER_PROXY_HEADER"`
	// AllowIngress says whether clients may come into the mesh through this server.
	// False makes it an internal mesh hop that only other servers reach, and the tower
	// never gives it to a client. Unset allows ingress.
	AllowIngress *bool `json:"allow_ingress,omitempty" env:"MOLE_SERVER_ALLOW_INGRESS"`
	// DisableWebRTC closes the WebRTC transport, which is otherwise open, to servers and
	// clients alike. WebRTC.Peer.Disable and WebRTC.Client.Disable close one side.
	DisableWebRTC bool `json:"disable_webrtc,omitempty" env:"MOLE_SERVER_DISABLE_WEBRTC"`
	// WebRTC configures the transport separately for other servers and for clients,
	// which usually sit on different networks.
	WebRTC ServerWebRTCConfig `json:"webrtc"`
	// PublicIPOverride is the routable host or IP consumers dial to reach the websocket
	// and TCP listeners, for a server on a wildcard bind or behind NAT. A bare host or
	// IP. WebRTC ignores it.
	PublicIPOverride string `json:"public_ip_override,omitempty" env:"MOLE_SERVER_PUBLIC_IP_OVERRIDE"`
	// DrainTimeout bounds how long a stopping server waits for its streams to finish
	// after asking the tower to move its clients. Zero uses DefaultDrainTimeout. A
	// supervisor's grace period (Kubernetes' terminationGracePeriodSeconds) must be longer.
	DrainTimeout Duration `json:"drain_timeout,omitempty" env:"MOLE_SERVER_DRAIN_TIMEOUT"`
	// Reconnect is how long a server keeps trying to rejoin the tower after its RPC
	// channel drops before it exits. Zero uses DefaultReconnect. Keep it below the
	// tower's server grace, or an ephemeral server rejoins an identity already removed.
	Reconnect Duration `json:"reconnect,omitempty" env:"MOLE_SERVER_RECONNECT"`
	// TrafficReport is how often the server reports the bytes it relayed to the tower.
	// Zero uses DefaultTrafficReport.
	TrafficReport Duration `json:"traffic_report,omitempty" env:"MOLE_SERVER_TRAFFIC_REPORT"`
	// ICEServers are STUN/TURN URLs used by WebRTC. Empty uses a public STUN server,
	// which is enough to discover a reflexive address but cannot relay; add a TURN
	// URL for peers that cannot hole punch.
	ICEServers []string `json:"ice_servers,omitempty" env:"MOLE_SERVER_ICE_SERVERS"`
	// AutoExport maintains a Unix socket per reachable tunnel under ExportDir, which
	// makes tunnels reachable on the server itself. Setting ExportDir is enough on its
	// own; see ExportsEnabled.
	AutoExport bool `json:"auto_export,omitempty" env:"MOLE_SERVER_AUTO_EXPORT"`
	// ExportDir is the directory those sockets live in. Naming one enables exporting.
	// Empty uses DefaultServerExportDir.
	ExportDir string `json:"export_dir,omitempty" env:"MOLE_SERVER_EXPORT_DIR"`
}

// ExportsEnabled reports whether this server exposes reachable tunnels as Unix
// sockets. Either AutoExport or ExportDir turns it on.
func (s ServerConfig) ExportsEnabled() bool {
	return s.AutoExport || s.ExportDir != ""
}

// DefaultTower returns a TowerConfig with defaults.
func DefaultTower() TowerConfig {
	return TowerConfig{
		Listen:      ":8080",
		Database:    "mole-tower.db",
		Ephemeral:   DefaultEphemeral,
		Rebalance:   DefaultRebalance,
		ServerGrace: DefaultServerGrace,
	}
}

// DefaultEphemeral is how long an unrenewed ephemeral client survives. Clients renew
// far more often, so a lapse this long means the client is gone.
const DefaultEphemeral = Duration(30 * time.Minute)

// DefaultRebalance is how often the tower evens out clients across servers, and the
// warm-up a returning server waits before taking any.
const DefaultRebalance = Duration(30 * time.Second)

// DefaultReconnect is how long a server tries to rejoin a tower it lost.
const DefaultReconnect = Duration(90 * time.Second)

// DefaultServerGrace is how long a disconnected ephemeral server is kept.
const DefaultServerGrace = Duration(2 * time.Minute)

// DefaultDrainTimeout is how long a stopping server waits for in-flight streams.
const DefaultDrainTimeout = Duration(30 * time.Second)

// DefaultTrafficReport is how often a server reports relayed traffic to the tower.
const DefaultTrafficReport = Duration(15 * time.Second)

// DefaultTrafficRetention is how long the gorm traffic backend keeps rows: 30 days.
const DefaultTrafficRetention = Duration(30 * 24 * time.Hour)

// DefaultClientStatePath returns where a client persists the id the tower issued it:
// beside its session in the user config directory, or in the working directory when
// there is no home.
func DefaultClientStatePath() string {
	dir, err := UserConfigDir()
	if err != nil || dir == "" {
		return "mole-client.state.json"
	}
	return filepath.Join(dir, "client.state.json")
}

// DefaultClientExportDir and DefaultServerExportDir are where each role's export
// sockets live, under RuntimeDir. They are separate because each role reconciles its
// directory against its own reach and would delete the other's sockets.
func DefaultClientExportDir() string { return filepath.Join(RuntimeDir(), "client") }
func DefaultServerExportDir() string { return filepath.Join(RuntimeDir(), "server") }

// DefaultClient returns a ClientConfig with defaults.
func DefaultClient() ClientConfig {
	return ClientConfig{
		TowerURL:  "http://127.0.0.1:8080",
		StateFile: DefaultClientStatePath(),
	}
}

// DefaultServer returns a ServerConfig with defaults. Websocket is on at a fixed
// port so an operator can publish it.
func DefaultServer() ServerConfig {
	return ServerConfig{
		TowerURL:  "http://127.0.0.1:8080",
		StateFile: "mole-server.state.json",
		WSListen:  ":7100",
	}
}
