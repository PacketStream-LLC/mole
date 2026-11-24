// Package config defines the configuration structures for the mole tower,
// client and server roles. Configuration can be supplied via a JSON file and
// overridden by environment variables, which makes it convenient for Docker
// based deployments.
//
// Architecture note: the tower is strictly a control plane. It exposes a REST
// API (huma/fiber) for registration, auth, ownership and listing, plus an RPC
// channel over websocket (e.g. /v1/clients/:id/rpc). The tower never carries
// tunnel bytes.
//
// Only a SERVER listens, because it is the deployed component with a routable
// address. A client -- exporting or consuming -- only ever dials out: an exporting
// client holds an outbound session to a server and the server opens streams back down
// it. That is why ClientConfig has no listen address of any kind.
package config

import (
	"path/filepath"
	"time"
)

// TowerConfig configures the orchestration server (control plane only).
type TowerConfig struct {
	// Listen is the address the tower binds for the REST control plane and the
	// per-agent RPC websocket endpoints.
	Listen string `json:"listen" env:"MOLE_TOWER_LISTEN"`
	// ProxyProtocol says the listener sits behind an L4 load balancer that prefixes
	// every connection with a PROXY protocol header (v1 or v2). The header is then
	// required, and requests report the client it names.
	ProxyProtocol bool `json:"proxy_protocol,omitempty" env:"MOLE_TOWER_PROXY_PROTOCOL"`
	// TrustedProxies are the proxies (IPs or CIDRs) in front of the tower whose
	// X-Forwarded-For is believed for the client's address, e.g. an ingress gateway's
	// pod network. Empty believes no one.
	TrustedProxies []string `json:"trusted_proxies,omitempty" env:"MOLE_TOWER_TRUSTED_PROXIES"`
	// ProxyHeader is the header a trusted proxy names the client in. Empty uses
	// X-Forwarded-For; behind Cloudflare it is CF-Connecting-IP.
	ProxyHeader string `json:"proxy_header,omitempty" env:"MOLE_TOWER_PROXY_HEADER"`
	// Database is the DSN of the tower's backing store. The engine is taken from the
	// DSN, so there is no separate driver setting to disagree with it:
	//
	//	/data/mole-tower.db                        SQLite (a bare path)
	//	postgres://user:pass@host:5432/mole        PostgreSQL
	//	mysql://user:pass@host:3306/mole           MySQL or MariaDB
	//
	// SQLite is the default and needs no scheme, which is why a plain path keeps
	// working. It suits a single tower; the server engines are for a tower that
	// needs to survive its container or share state.
	Database string `json:"database" env:"MOLE_TOWER_DATABASE"`
	// BootstrapToken, when set, is inserted on startup as an ADMIN token, so an
	// operator can mint per-agent credentials before any other credential exists.
	// It is not meant to be handed to agents: use `mole-server tokens add` for a
	// server, and `mole login` for a client.
	BootstrapToken string `json:"bootstrap_token" env:"MOLE_TOWER_BOOTSTRAP_TOKEN"`
	// AuthProvider names the registered auth provider supplying the resolver and
	// ownership store. Empty selects the built-in "local" provider. A provider
	// must be compiled into the binary to be selectable, which build tags control.
	AuthProvider string `json:"auth_provider" env:"MOLE_TOWER_AUTH_PROVIDER"`
	// CORSOrigins lists the browser origins allowed to call the API, for the admin
	// UI. Empty (the default) disables CORS entirely, so a tower without a UI
	// accepts no cross-origin requests. Each entry must be a concrete origin:
	// "*" is rejected because these endpoints are credentialed.
	CORSOrigins []string `json:"cors_origins" env:"MOLE_TOWER_CORS_ORIGINS"`
	// ExternalURL is the address agents and operators reach this tower at, e.g.
	// "https://tower.example.com". It is what `mole login --tower` should be given.
	//
	// It exists because this is the one thing a tower cannot discover about itself.
	// Listen is a BIND, and ":8080" names no host at all; behind a reverse proxy the
	// scheme, port and hostname a client uses are all the proxy's, none of which
	// appear on any local interface. The same reasoning as a server's
	// PublicIPOverride, but a URL rather than a bare host: a client dials the tower
	// as an HTTP endpoint, so the scheme is part of the answer and TLS is usually
	// terminated somewhere else entirely.
	//
	// Empty falls back to whatever origin the browser used to load the UI, which is
	// right often enough to be a sane default and wrong exactly when a deployment has
	// several names for one tower.
	ExternalURL string `json:"external_url" env:"MOLE_TOWER_EXTERNAL_URL"`
	// BootstrapAdmin and BootstrapAdminPassword seed an initial admin account for the
	// "local" provider, so an operator can sign in to a fresh deployment. An existing
	// account is left untouched. Prefer `mole-server users add` for anything beyond
	// first-run setup: a password in config or the environment is easier to leak.
	BootstrapAdmin         string `json:"bootstrap_admin" env:"MOLE_TOWER_BOOTSTRAP_ADMIN"`
	BootstrapAdminPassword string `json:"bootstrap_admin_password" env:"MOLE_TOWER_BOOTSTRAP_ADMIN_PASSWORD"`
	// Ephemeral is how long an ephemeral client survives without renewing before the
	// tower deletes it, written with a unit: "30m", "2h".
	//
	// The name carries no "timeout" because the value already is one: a duration
	// named ephemeral can only be how long the ephemeral thing lasts, and the suffix
	// would restate what the type says.
	//
	// An ephemeral client is consume-only and cannot be relied upon to announce that
	// it is gone -- a browser tab above all, where the laptop closes or the page
	// navigates away with nothing sent. So it holds a lease and renews on a timer,
	// and this is the deadline it renews against: stop renewing and the row is reaped
	// rather than accumulating one per page load, forever.
	//
	// It is a TOWER setting because the tower is what enforces it. The deadline is
	// judged against the tower's clock and acted on by the tower's reaper, so a
	// client that asked for its own would be asking to be trusted about when to stop
	// existing -- exactly the assumption ephemerality exists to avoid.
	//
	// Zero disables reaping, which is a deliberate escape hatch rather than the
	// default: it leaves the rows to an operator, and is only right for a deployment
	// that has decided to manage them itself.
	Ephemeral Duration `json:"ephemeral" env:"MOLE_TOWER_EPHEMERAL"`
	// Rebalance is how often the tower evens out exporting clients across servers,
	// and how long a newly selectable server must stay up before it is given any.
	//
	// Without it a fleet never heals from a rolling restart: every client moves off
	// the server being restarted onto the one still running, and nothing moves them
	// back once the restarted server returns. Clients are moved a few at a time with
	// the same make-before-break hand-off a drain uses, so a rebalance cuts no stream.
	//
	// Zero disables rebalancing; clients then stay wherever they attached.
	Rebalance Duration `json:"rebalance" env:"MOLE_TOWER_REBALANCE"`
	// ServerGrace is how long an ephemeral server may stay disconnected before the
	// tower removes it. One that stops cleanly deletes itself; this is for one that
	// crashed or lost its node. It is a grace rather than an instant removal so a
	// server riding out a brief network drop, or a tower restart, keeps its identity.
	//
	// Zero leaves dead ephemeral servers to an operator.
	ServerGrace Duration `json:"server_grace" env:"MOLE_TOWER_SERVER_GRACE"`
	// DisableRelay refuses the relayed path for every tunnel this tower brokers. It
	// is an administrative kill switch, for taking the server fleet out of the byte
	// path without deleting the tunnels that use it.
	//
	// A relayed tunnel is DENIED, not quietly moved to the direct path. The two modes
	// are not interchangeable in the direction that matters here: relayed exists so
	// neither end learns the other's address, and the direct path negotiates ICE
	// between them, which discloses exactly that. Promoting those sessions would turn
	// a switch meant to carry less traffic into one that leaks peer addresses, so
	// relayed stops working and says so while "direct" tunnels keep negotiating.
	//
	// It also means a "direct" tunnel loses its fallback: when ICE cannot negotiate
	// there is nothing behind it any more, and that session fails. That is the point
	// of the switch, and it is why this is a deployment-level setting rather than
	// something a consumer can ask for per session.
	DisableRelay bool `json:"disable_relay,omitempty" env:"MOLE_TOWER_DISABLE_RELAY"`
	// Traffic configures where the tower keeps relayed-traffic statistics.
	Traffic TrafficConfig `json:"traffic"`
	// Valkey, when set, lets several towers serve one deployment. Without it the tower
	// is a single instance: which agents are connected, and how to reach them, lives in
	// its process.
	Valkey ValkeyConfig `json:"valkey"`
	// ClientAuth is how mole clients sign in, served at /v1/client-auth/methods. It
	// is kept apart from the auth provider, which signs in the web UI.
	ClientAuth ClientAuthConfig `json:"client_auth"`
}

// ClientAuthConfig is the OAuth2 client mole clients sign in with: the mole-client,
// a public client they drive themselves with PKCE and a loopback redirect. Without
// it mole clients are offered no OAuth2 sign-in.
type ClientAuthConfig struct {
	ClientID string `json:"client_id,omitempty" env:"MOLE_TOWER_CLIENT_AUTH_CLIENT_ID"`
	// Issuer and Scopes default to those of the auth provider's OAuth2 sign-in, since
	// both clients belong to the same identity provider.
	Issuer string   `json:"issuer,omitempty" env:"MOLE_TOWER_CLIENT_AUTH_ISSUER"`
	Scopes []string `json:"scopes,omitempty" env:"MOLE_TOWER_CLIENT_AUTH_SCOPES"`
}

// ValkeyConfig is the valkey (or Redis) the towers of one deployment share. Through it
// each tower sees the agents connected to the others, reaches them, and takes RPC
// tickets and relayed-session records another tower issued.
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
	// Bind lists the local IPs ICE gathers candidates on -- host, STUN and TURN
	// alike. Empty discovers on every address. Each must be assigned to this host, or
	// the server refuses to start.
	Bind []string `json:"bind,omitempty" env:"MOLE_SERVER_WEBRTC_PEER_BIND"`
}

// WebRTCClientConfig configures WebRTC with clients.
type WebRTCClientConfig struct {
	// Disable stops clients reaching this server over WebRTC, while other servers
	// still can. For a server that is only an internal mesh hop, or one whose clients
	// should come in through websocket or TCP alone.
	Disable bool `json:"disable,omitempty" env:"MOLE_SERVER_WEBRTC_CLIENT_DISABLE"`
	// Bind is as WebRTCPeerConfig.Bind, for clients.
	Bind []string `json:"bind,omitempty" env:"MOLE_SERVER_WEBRTC_CLIENT_BIND"`
}

// IngressAllowed reports whether clients may come into the mesh through this server.
// Unset allows it, which is what every server did before the setting existed.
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
	// the default, and suits a standalone tower.
	TrafficBackendGORM = "gorm"
	// TrafficBackendKafka streams traffic to Kafka for ClickHouse to ingest, and
	// queries ClickHouse. It is for a deployment at scale.
	TrafficBackendKafka = "kafka"
	// TrafficBackendOff discards traffic reports.
	TrafficBackendOff = "off"
)

// TrafficConfig configures relayed-traffic statistics.
//
// Servers report the bytes they relay whatever this says; the tower decides what to
// keep. The tower's database is the right home only while it is small: every relayed
// session costs a row per minute, so a busy deployment sends the stream to Kafka and
// lets ClickHouse hold and aggregate it.
type TrafficConfig struct {
	// Backend is "gorm" (the default), "kafka" or "off".
	Backend string `json:"backend,omitempty" env:"MOLE_TOWER_TRAFFIC_BACKEND"`
	// Retention is how long the gorm backend keeps per-minute rows. Zero uses
	// DefaultTrafficRetention. The kafka backend leaves retention to ClickHouse's TTLs.
	Retention Duration           `json:"retention,omitempty" env:"MOLE_TOWER_TRAFFIC_RETENTION"`
	Kafka     TrafficKafkaConfig `json:"kafka"`
	// ClickHouse is where a kafka-backed tower reads traffic back from, and what
	// `tower clickhouse-provision` builds the schema in. Without hosts traffic is
	// still streamed, but this tower cannot answer queries about it.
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

// ClientConfig configures a client: the single edge role. A client signs in to
// the tower, MAY export local services as tunnels, and can connect to tunnels
// it owns.
type ClientConfig struct {
	TowerURL string `json:"tower_url" env:"MOLE_TOWER_URL"`
	// Token is optional. A client's normal credential is its USER identity, obtained
	// with `mole login` and stored separately; setting one here overrides that, for
	// cases where a token was issued out of band.
	Token string `json:"token" env:"MOLE_TOKEN"`
	Name  string `json:"name" env:"MOLE_CLIENT_NAME"`
	// Ephemeral makes this client delete its own identity when it stops.
	//
	// It is for a client that is not coming back: a container that runs once, a laptop
	// session, a CI job. Without it the tower keeps the row -- correctly, since an
	// ordinary client's identity outlives any single run and is removed only by an
	// operator -- so a fleet of one-shot clients would leave a row behind each time.
	//
	// Deletion is best effort and happens on a clean shutdown. A client that is killed
	// or loses power cannot announce anything, so the row survives; that is the case a
	// lease exists to cover, and this is not a substitute for one. It does mean an
	// ephemeral client persists no state file either: an id it deletes on the way out is
	// not one it can re-attach with.
	Ephemeral bool `json:"ephemeral,omitempty" env:"MOLE_CLIENT_EPHEMERAL"`
	// StateFile persists the client_id the tower issued, so a restart re-attaches as
	// the SAME client.
	//
	// It matters because the tower owns tunnel configuration and keys it to a client
	// id. A client that forgot its id would register as a new one and be assigned
	// nothing, leaving every tunnel defined for it attached to a row nothing is
	// serving -- so the tunnels would appear to vanish on a restart.
	//
	// Empty disables persistence, which keeps the identity ephemeral. That is what an
	// intentionally short-lived client wants and nothing else does; see
	// DefaultClientStatePath for the default.
	StateFile string `json:"state_file" env:"MOLE_CLIENT_STATE_FILE"`
	// DisableWebRTC turns OFF the peer-to-peer path for tunnels in "direct" mode.
	//
	// It is opt-OUT because the path costs nothing to have available: it binds no port
	// and needs no reachable address -- both peers dial out to the tower's signaling
	// channel and ICE negotiates between them -- and a tunnel that cannot negotiate one
	// falls back to a server anyway. Requiring a flag to enable it meant a "direct"
	// tunnel silently took the relayed path on any client whose operator had not thought
	// to pass one, which is the opposite of what they asked for by choosing that mode.
	//
	// Turning it off is still worth being able to do: a deployment that forbids
	// arbitrary outbound UDP, or one that wants every session on a path it can observe,
	// has a reason.
	//
	// There is deliberately no listen address of any kind on a client. A client is an
	// edge agent -- behind NAT, in a container, on a laptop -- so it has no port a
	// consumer could reach, and pretending otherwise is what made a loopback address
	// get advertised as if it were routable. Listening is the server's job; see
	// ServerConfig.
	DisableWebRTC bool `json:"disable_webrtc,omitempty" env:"MOLE_CLIENT_DISABLE_WEBRTC"`
	// ICEServers are STUN/TURN URLs for the peer-to-peer path. Empty uses a public
	// STUN server.
	ICEServers []string `json:"ice_servers,omitempty" env:"MOLE_CLIENT_ICE_SERVERS"`
	// AutoExport maintains a Unix socket per reachable tunnel under ExportDir, so
	// everything this client can reach is available locally as a file path.
	//
	// It is how a machine running the client daemon reaches OTHER tunnels. Consuming a
	// tunnel needs a process holding a connection to the tower for as long as the
	// listener is open, and the daemon is already that process -- so accessing other
	// tunnels is its job, not a second connection's. A one-shot command that opened
	// its own listener would take it away again when it exited.
	//
	// The server has the same setting for the same reason; see ServerConfig.
	// Setting ExportDir is enough on its own; see ExportsEnabled.
	AutoExport bool `json:"auto_export,omitempty" env:"MOLE_CLIENT_AUTO_EXPORT"`
	// ExportDir is the directory those sockets live in. Empty uses
	// DefaultClientExportDir.
	//
	// Naming a directory ENABLES exporting: asking for somewhere to put the sockets is
	// how one asks for the sockets. The alternative accepted --export-dir, exported
	// nothing, and said nothing about why -- the same reasoning as the server's listen
	// addresses, where configuring one is what opens it.
	ExportDir string `json:"export_dir,omitempty" env:"MOLE_CLIENT_EXPORT_DIR"`
}

// ExportsEnabled reports whether this client should expose the tunnels it can reach as
// Unix sockets.
//
// Either setting turns it on. A directory without the flag is a request for exports --
// there is nothing else a directory could be for -- and ignoring it produced the worst
// possible outcome: a daemon that started, printed nothing unusual, and left an empty
// directory with no explanation.
func (c ClientConfig) ExportsEnabled() bool {
	return c.AutoExport || c.ExportDir != ""
}

// ServerConfig configures a server. Servers connect to the tower only.
//
// This is the ONLY role that listens. Exporting clients dial in and hold their
// sessions open here, consumers dial in to be bridged onto them, and both directions
// work from behind NAT because neither end has to accept a connection.
type ServerConfig struct {
	TowerURL string `json:"tower_url" env:"MOLE_TOWER_URL"`
	// Token is required and must be an ADMIN token: registering a server requires
	// admin, and admin is what grants it reach across owners. Mint one per server with
	// `mole-server tokens add --admin` so it can be revoked on its own.
	Token             string `json:"token" env:"MOLE_TOKEN"`
	OAuthTokenURL     string `json:"oauth_token_url,omitempty" env:"MOLE_SERVER_OAUTH_TOKEN_URL"`
	OAuthClientID     string `json:"oauth_client_id,omitempty" env:"MOLE_SERVER_OAUTH_CLIENT_ID"`
	OAuthClientSecret string `json:"oauth_client_secret,omitempty" env:"MOLE_SERVER_OAUTH_CLIENT_SECRET"`
	OAuthAudience     string `json:"oauth_audience,omitempty" env:"MOLE_SERVER_OAUTH_AUDIENCE"`
	Name              string `json:"name" env:"MOLE_SERVER_NAME"`
	// StateFile persists the server_id issued by the tower so it is reused
	// across restarts.
	StateFile string `json:"state_file" env:"MOLE_SERVER_STATE_FILE"`
	// Ephemeral gives this server an identity that lasts one run instead: it ignores
	// StateFile, registers fresh on every start and deletes its own row once it has
	// drained. Nothing a server holds outlives the process, so this is the natural
	// mode for a platform that restarts servers at will.
	Ephemeral bool `json:"ephemeral,omitempty" env:"MOLE_SERVER_EPHEMERAL"`
	// Tunnel transports. Each has its own listen address, because two listeners
	// cannot share a port -- and configuring one is what enables it, so there is no
	// separate on/off switch to contradict it.
	//
	// WSListen is the websocket bind ("host:port", or ":7100" for all interfaces).
	// Websocket is the transport that works anywhere plain HTTP does, so it is the
	// one to publish if only one port is available. Empty leaves it closed.
	WSListen       string `json:"ws_listen,omitempty" env:"MOLE_SERVER_WS_LISTEN"`
	WSAdvertiseURL string `json:"ws_advertise_url,omitempty" env:"MOLE_SERVER_WS_ADVERTISE_URL"`
	// PeerURL is where other servers reach this one directly, e.g.
	// "ws://10.0.3.7:7100/data" from the pod IP.
	//
	// It is what lets several servers share ONE public WSAdvertiseURL behind a load
	// balancer. Each server advertises that URL with its own id attached, and a
	// server that receives a connection meant for another forwards it to the other's
	// PeerURL. So a server needs no hostname of its own, and a fleet scales and
	// restarts like any stateless deployment.
	PeerURL string `json:"peer_url,omitempty" env:"MOLE_SERVER_PEER_URL"`
	// TCPListen is the raw TCP bind. Cheaper than websocket (no HTTP handshake, no
	// per-frame masking) but needs a directly reachable port of its own. Empty
	// leaves it closed.
	TCPListen string `json:"tcp_listen,omitempty" env:"MOLE_SERVER_TCP_LISTEN"`
	// TCPProxyProtocol and WSProxyProtocol say the tcp or websocket listener sits
	// behind an L4 load balancer that prefixes every connection with a PROXY protocol
	// header (v1 or v2). The header is then required on that listener, and the client
	// it names is the one traffic statistics and a tunnel's PROXY header carry.
	TCPProxyProtocol bool `json:"tcp_proxy_protocol,omitempty" env:"MOLE_SERVER_TCP_PROXY_PROTOCOL"`
	WSProxyProtocol  bool `json:"ws_proxy_protocol,omitempty" env:"MOLE_SERVER_WS_PROXY_PROTOCOL"`
	// TrustedProxies are the proxies (IPs or CIDRs) in front of the websocket listener
	// whose X-Forwarded-For is believed for the client's address -- an ingress gateway,
	// and the other servers that forward to this one through their shared public URL.
	// Empty believes no one.
	TrustedProxies []string `json:"trusted_proxies,omitempty" env:"MOLE_SERVER_TRUSTED_PROXIES"`
	// ProxyHeader is the header a trusted proxy names the client in. Empty uses
	// X-Forwarded-For; behind Cloudflare it is CF-Connecting-IP.
	ProxyHeader string `json:"proxy_header,omitempty" env:"MOLE_SERVER_PROXY_HEADER"`
	// AllowIngress says whether clients may come into the mesh through this server:
	// exporters attaching to it and consumers entering through it. False makes it an
	// internal mesh hop that only other servers reach -- every endpoint it advertises
	// is for servers alone, and the tower never gives it to a client. Unset allows
	// ingress.
	AllowIngress *bool `json:"allow_ingress,omitempty" env:"MOLE_SERVER_ALLOW_INGRESS"`
	// DisableWebRTC closes the WebRTC transport, which is otherwise open, to servers
	// and clients alike. WebRTC.Peer.Disable and WebRTC.Client.Disable close one side.
	//
	// Unlike the listen addresses above it needs no configuration to work: it binds no
	// port, ICE allocates its own sockets, and peers reach it by signaling through the
	// tower. So there is nothing for an operator to get right, and it is the transport
	// that reaches a peer the other two cannot -- which is why it is on unless a
	// deployment says otherwise.
	DisableWebRTC bool `json:"disable_webrtc,omitempty" env:"MOLE_SERVER_DISABLE_WEBRTC"`
	// WebRTC splits the WebRTC transport into the two kinds of peer a server meets:
	// other servers, which it forwards meshed sessions to, and clients. They usually
	// sit on different networks -- servers on a private one, clients on the public
	// side -- so each has its own addresses.
	WebRTC ServerWebRTCConfig `json:"webrtc"`
	// PublicIPOverride is the routable host or IP consumers should dial to reach the
	// port-binding transports above.
	//
	// It exists because this is the one value that cannot be discovered from inside
	// the process: a wildcard bind names no interface, and behind NAT or in a
	// container the routable address is not on any local interface at all. Everything
	// else -- port, scheme, path -- the transport already knows about itself.
	//
	// A bare host or IP. WebRTC ignores it; STUN discovers the equivalent.
	PublicIPOverride string `json:"public_ip_override,omitempty" env:"MOLE_SERVER_PUBLIC_IP_OVERRIDE"`
	// DrainTimeout bounds how long a stopping server waits for the streams flowing
	// through it to finish after it has asked the tower to move its clients elsewhere.
	// Zero uses DefaultDrainTimeout. A supervisor's own grace period (Kubernetes'
	// terminationGracePeriodSeconds) must be longer, or it kills the server mid-drain.
	DrainTimeout Duration `json:"drain_timeout,omitempty" env:"MOLE_SERVER_DRAIN_TIMEOUT"`
	// Reconnect is how long a server keeps trying to rejoin the tower after its RPC
	// channel drops, before it gives up and exits. Zero uses DefaultReconnect. It
	// should stay below the tower's server grace, or an ephemeral server could rejoin
	// an identity the tower has already removed (it then exits anyway).
	Reconnect Duration `json:"reconnect,omitempty" env:"MOLE_SERVER_RECONNECT"`
	// TrafficReport is how often the server reports the bytes it relayed to the tower.
	// Zero uses DefaultTrafficReport. A shorter interval makes the tower's view fresher
	// at the cost of more, smaller reports; nothing is lost either way, because what a
	// report does not carry is in the next one.
	TrafficReport Duration `json:"traffic_report,omitempty" env:"MOLE_SERVER_TRAFFIC_REPORT"`
	// ICEServers are STUN/TURN URLs used by WebRTC. Empty uses a public STUN server,
	// which is enough to discover a reflexive address but cannot relay; add a TURN
	// URL for peers that cannot hole punch.
	ICEServers []string `json:"ice_servers,omitempty" env:"MOLE_SERVER_ICE_SERVERS"`
	// AutoExport maintains a Unix socket per reachable tunnel under ExportDir, which
	// is what makes a tunnel reachable ON the server rather than only through it.
	//
	// It is configuration rather than a flag-only option because a deployment that
	// cannot set it in its config file or environment cannot enable it at all -- and a
	// compose or systemd deployment configures everything else that way.
	// Setting ExportDir is enough on its own; see ExportsEnabled.
	AutoExport bool `json:"auto_export,omitempty" env:"MOLE_SERVER_AUTO_EXPORT"`
	// ExportDir is the directory those sockets live in. Empty uses
	// DefaultServerExportDir.
	//
	// Naming a directory ENABLES exporting, exactly as it does for a client and for the
	// same reason: a directory is only ever asked for in order to be filled.
	ExportDir string `json:"export_dir,omitempty" env:"MOLE_SERVER_EXPORT_DIR"`
}

// ExportsEnabled reports whether this server should expose reachable tunnels as Unix
// sockets. Either setting turns it on; see ClientConfig.ExportsEnabled.
func (s ServerConfig) ExportsEnabled() bool {
	return s.AutoExport || s.ExportDir != ""
}

// DefaultTower returns a TowerConfig populated with sane defaults.
//
// Ephemeral is set, because the alternative default is unbounded growth: an ephemeral
// client exists to be forgotten, and a tower that never reaps one keeps a row for every
// browser tab that ever loaded the console.
func DefaultTower() TowerConfig {
	return TowerConfig{
		Listen:      ":8080",
		Database:    "mole-tower.db",
		Ephemeral:   DefaultEphemeral,
		Rebalance:   DefaultRebalance,
		ServerGrace: DefaultServerGrace,
	}
}

// DefaultEphemeral is how long an unrenewed ephemeral client survives.
//
// 30 minutes is long enough to be forgiving of a laptop that slept or a network that
// dropped -- the client renews far more often than this, so a lapse means it is really
// gone, not merely quiet -- and short enough that a reaped row is not still listed when
// an operator goes looking for what is connected.
const DefaultEphemeral = Duration(30 * time.Minute)

// DefaultRebalance is how often the tower evens out clients across servers. It is
// also the warm-up a returning server waits before taking any, which keeps a server
// that is flapping from being handed clients it is about to drop.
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

// DefaultClientStatePath returns where a client persists the id the tower issued it.
//
// It sits beside the client's session, because the two answer the same question --
// which tower this machine is signed in to, and as which client -- and splitting them
// across directories is a thing an operator has to learn rather than guess.
//
// A machine with no home directory has nowhere per-user to write, so it falls back to
// the working directory rather than failing: the id has to go somewhere, and a daemon
// packaged for a system will set state_file explicitly anyway.
func DefaultClientStatePath() string {
	dir, err := UserConfigDir()
	if err != nil || dir == "" {
		return "mole-client.state.json"
	}
	return filepath.Join(dir, "client.state.json")
}

// DefaultClientExportDir and DefaultServerExportDir are where each role's export
// sockets live.
//
// Both sit under the RUNTIME directory, not the config directory: a socket only means
// anything while the process that bound it is alive, and the runtime directory is the
// one the system clears on reboot. See RuntimeDir for how that resolves.
//
// The two roles get separate subdirectories because both can run on one machine and
// each reconciles its directory against its OWN reach -- a client sees the tunnels its
// owner owns, a server sees every tunnel there is. Sharing one directory would have
// each of them deleting the other's sockets as "no longer reachable".
func DefaultClientExportDir() string { return filepath.Join(RuntimeDir(), "client") }
func DefaultServerExportDir() string { return filepath.Join(RuntimeDir(), "server") }

// DefaultClient returns a ClientConfig populated with sane defaults.
//
// StateFile is set, so a client re-attaches as the same client across restarts. It has
// to be: the tower keys tunnel configuration to a client id, so a client that forgot
// its own would come back as a stranger and be assigned none of its tunnels.
//
// A client listens on NOTHING, and there is no configuration that would change that.
// It dials the tower, and for a tunnel it exports it dials a server and holds that
// session open for the server to open streams back down. That works from behind NAT
// with no ports published, which is the only assumption an edge agent can make.
func DefaultClient() ClientConfig {
	return ClientConfig{
		TowerURL:  "http://127.0.0.1:8080",
		StateFile: DefaultClientStatePath(),
	}
}

// DefaultServer returns a ServerConfig populated with sane defaults.
//
// Websocket is on because a server that listens on nothing cannot carry bytes, and it is
// the transport that survives proxies. The port is fixed rather than ephemeral so an
// operator can publish it; TCP and WebRTC are opt-in, since one needs a second
// published port and the other needs signaling.
func DefaultServer() ServerConfig {
	return ServerConfig{
		TowerURL:  "http://127.0.0.1:8080",
		StateFile: "mole-server.state.json",
		WSListen:  ":7100",
	}
}
