// Package protocol defines the wire types shared by the mole tower, clients and
// servers: REST DTOs, RPC signaling messages and the tunnel stream handshake.
// The tower only signals; tunnel bytes never pass through it.
package protocol

// Role is the kind of agent registering with the tower.
type Role string

const (
	// RoleClient is an edge agent. It exports tunnels and connects to tunnels it owns.
	RoleClient Role = "client"
	// RoleServer carries relayed tunnels. Registering one needs an admin credential.
	RoleServer Role = "server"
)

// TunnelMode is how a consumer's bytes reach an exporting client. Clients never
// listen, so in both modes each end dials out.
type TunnelMode = string

const (
	// ModeDirect is peer-to-peer over WebRTC, signaled through the tower. A session
	// falls back to ModeRelayed when ICE cannot negotiate.
	ModeDirect TunnelMode = "direct"
	// ModeRelayed routes the bytes through a server, down the session the exporting
	// client holds to it. It is the default.
	ModeRelayed TunnelMode = "relayed"
)

// --- REST DTOs ---

// RegisterClientRequest registers a client. A non-empty ID re-attaches a
// previously issued identity. It declares no tunnels: the tower assigns them.
type RegisterClientRequest struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Ephemeral asks for a consume-only client on a renewable lease, for callers
	// that may vanish without cleaning up, such as a browser tab.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// RegisterClientResponse returns the client's identity and its full tunnel
// assignment.
type RegisterClientResponse struct {
	ID      string             `json:"id"`
	Tunnels []TunnelAssignment `json:"tunnels"`
	// Lease is set only for an ephemeral client.
	Lease *Lease `json:"lease,omitempty"`
	// RPCTicket is a short-lived, one-time credential for opening an ephemeral
	// client's browser WebSocket, so the REST bearer credential stays off that URL.
	RPCTicket string `json:"rpc_ticket,omitempty"`
}

// Lease is the deadline an ephemeral client lives under. The tower judges
// ExpiresAt; the client waits RenewAfterSeconds, which needs no agreed clock.
type Lease struct {
	// ExpiresAt is RFC3339, in UTC.
	ExpiresAt string `json:"expires_at"`
	// RenewAfterSeconds is shorter than the lease, so one missed renewal does not
	// lapse it.
	RenewAfterSeconds float64 `json:"renew_after_seconds"`
}

// RegisterServerRequest registers a server. A non-empty ID re-attaches a
// previously issued identity.
type RegisterServerRequest struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Ephemeral registers a server whose identity lasts one run. The tower renews
	// its lease while the RPC socket is up and reaps the row once the lease lapses.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// RegisterServerResponse returns the issued server identity.
type RegisterServerResponse struct {
	ID string `json:"id"`
}

// TunnelInfo is a tunnel as shown to consumers. It must never carry the target.
type TunnelInfo struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	ClientID string     `json:"client_id"`
	Mode     TunnelMode `json:"mode"`
	// Protocol is "udp" for a tunnel that carries datagrams. Empty is TCP.
	Protocol TunnelProtocol `json:"protocol,omitempty"`
	// DirectOnly means a "direct" tunnel that is refused rather than relayed when
	// peer-to-peer cannot be negotiated.
	DirectOnly bool `json:"direct_only,omitempty"`
}

// TunnelProtocol is what a tunnel carries: a byte stream (TCP) or datagrams (UDP). TCP
// is stored and sent as empty, which is also what agents from before UDP say.
type TunnelProtocol = string

const (
	ProtocolTCP TunnelProtocol = ""
	ProtocolUDP TunnelProtocol = "udp"
)

// TunnelAssignment is a tunnel as told to the client that serves it, so it
// carries the Target. Consumers get TunnelInfo instead.
type TunnelAssignment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Target is the client-local address to dial.
	Target string     `json:"target"`
	Mode   TunnelMode `json:"mode"`
	// Protocol is "udp" when the target takes datagrams. Empty is TCP.
	Protocol TunnelProtocol `json:"protocol,omitempty"`
	// ProxyProtocol is the PROXY protocol version the client sends the target ahead
	// of a session's bytes. Empty sends none.
	ProxyProtocol ProxyProtocolVersion `json:"proxy_protocol,omitempty"`
}

// ProxyProtocolVersion is a PROXY protocol version, or empty for none.
type ProxyProtocolVersion = string

const (
	ProxyProtocolNone ProxyProtocolVersion = ""
	ProxyProtocolV1   ProxyProtocolVersion = "v1"
	ProxyProtocolV2   ProxyProtocolVersion = "v2"
)

// ListTunnelsResponse is returned by the tunnel listing endpoint.
type ListTunnelsResponse struct {
	Tunnels []TunnelInfo `json:"tunnels"`
}

// CreateTunnelRequest defines a tunnel on a client. This is the only way a
// tunnel comes to exist.
type CreateTunnelRequest struct {
	ClientID string `json:"client_id" required:"true"`
	Name     string `json:"name" required:"true"`
	// Target is the client-local address to dial. It never reaches a consumer.
	Target string `json:"target" required:"true"`
	// Mode defaults to "direct" when empty (towers before v0.3.0 defaulted to "relayed").
	Mode TunnelMode `json:"mode,omitempty"`
	// Protocol is "tcp" (the default) or "udp". It is fixed once the tunnel exists.
	Protocol TunnelProtocol `json:"protocol,omitempty" enum:",tcp,udp"`
	// ProxyProtocol is "v1" or "v2" to send the target a PROXY protocol header with
	// the end user's address. The target must expect one if set. Not for "udp".
	ProxyProtocol ProxyProtocolVersion `json:"proxy_protocol,omitempty" enum:",v1,v2"`
	// DirectOnly refuses a session rather than falling back to relayed when peer-to-peer
	// cannot be negotiated. Only a "direct" tunnel takes it.
	DirectOnly bool `json:"direct_only,omitempty"`
}

// UpdateTunnelRequest edits a tunnel. An omitted field is left as it is.
type UpdateTunnelRequest struct {
	Name   *string     `json:"name,omitempty"`
	Target *string     `json:"target,omitempty"`
	Mode   *TunnelMode `json:"mode,omitempty"`
	// ProxyProtocol set to "" turns the header off.
	ProxyProtocol *ProxyProtocolVersion `json:"proxy_protocol,omitempty" enum:",v1,v2"`
	// DirectOnly needs the tunnel to be "direct". Changing the mode to "relayed" turns
	// it off.
	DirectOnly *bool `json:"direct_only,omitempty"`
}

// TunnelDetail is a tunnel as shown to whoever may manage it, so it carries the
// Target. Consumers get TunnelInfo instead.
type TunnelDetail struct {
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	ClientID      string               `json:"client_id"`
	Target        string               `json:"target"`
	Mode          TunnelMode           `json:"mode"`
	Protocol      TunnelProtocol       `json:"protocol,omitempty"`
	ProxyProtocol ProxyProtocolVersion `json:"proxy_protocol,omitempty"`
	DirectOnly    bool                 `json:"direct_only,omitempty"`
}

type TunnelOwnership struct {
	TunnelID string     `json:"tunnel_id"`
	OwnerID  string     `json:"owner_id"`
	Owned    bool       `json:"owned"`
	Name     string     `json:"name"`
	Mode     TunnelMode `json:"mode"`
}

// --- management DTOs ---

// ClientInfo is the tower's view of a registered client. OwnerID is set only for
// callers with global reach.
type ClientInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ReportedName is the name the client last registered with. Name differs from
	// it once someone renames the client, and Renamed says so.
	ReportedName string `json:"reported_name,omitempty"`
	Renamed      bool   `json:"renamed,omitempty"`
	OwnerID      string `json:"owner_id,omitempty"`
	Connected    bool   `json:"connected"`
	// Datagrams says a connected client's version can serve "udp" tunnels.
	Datagrams   bool `json:"datagrams,omitempty"`
	TunnelCount int  `json:"tunnel_count"`
	// ZeroRated is set when an admin exempted this client's relayed traffic from
	// billing. An exemption of the user it is signed in as does not show here.
	ZeroRated bool `json:"zero_rated,omitempty"`
	// UserID is the account a connected client is signed in with. Only reported to
	// callers with global reach.
	UserID string `json:"user_id,omitempty"`
	// ServerID is the server this client holds its exporting session to. Empty when
	// not attached.
	ServerID string `json:"server_id,omitempty"`
	// Ephemeral marks a consume-only client on a renewable lease, which may vanish
	// from the list without that being an outage.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// ExpiresAt is when the lease lapses (RFC3339, UTC). Empty without a lease.
	ExpiresAt string `json:"expires_at,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// UpdateClientRequest renames a client. The name survives the client's
// reconnects. An empty name returns to the reported one.
type UpdateClientRequest struct {
	Name *string `json:"name,omitempty"`
}

// ListClientsResponse is returned by the client listing endpoint.
type ListClientsResponse struct {
	Clients []ClientInfo `json:"clients"`
}

// ServerInfo is the tower's view of a registered server.
type ServerInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OwnerID   string `json:"owner_id,omitempty"`
	Connected bool   `json:"connected"`
	// Endpoints are what this server advertises while connected, one per transport.
	Endpoints   []Endpoint `json:"endpoints,omitempty"`
	Maintenance bool       `json:"maintenance"`
	// Draining is set while a stopping server hands its clients to the others.
	Draining bool `json:"draining,omitempty"`
	// AllowIngress is set while this server takes clients from outside the mesh.
	// Only such a server is discovered, attached to, or sent evicted clients.
	// Without it the server is a mesh hop only other servers reach.
	AllowIngress bool `json:"allow_ingress"`
	// Public is set when the server allows ingress. Users see only public servers
	// and only their client endpoints; callers with global reach see everything.
	Public bool `json:"public"`
	// Clients is how many exporting clients hold a session here. The tower balances
	// on it.
	Clients int `json:"clients"`
	// Ephemeral: see RegisterServerRequest.Ephemeral.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// ZeroRated is set when an admin exempted the relayed traffic this server carries
	// from billing.
	ZeroRated bool `json:"zero_rated,omitempty"`
	// PeerURL: see AnnouncePayload.PeerURL. Only reported to callers with global
	// reach.
	PeerURL   string `json:"peer_url,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type SetServerMaintenanceRequest struct {
	Maintenance bool `json:"maintenance"`
}

type ServerMaintenanceResponse struct {
	ServerID       string `json:"server_id"`
	Maintenance    bool   `json:"maintenance"`
	EvictedClients int    `json:"evicted_clients"`
}

// What a zero rating can name.
const (
	ZeroRatingClient = "client"
	ZeroRatingServer = "server"
	ZeroRatingUser   = "user"
)

// SetZeroRatingRequest exempts a client, server or user from relay billing.
type SetZeroRatingRequest struct {
	Kind string `json:"kind" enum:"client,server,user"`
	ID   string `json:"id" minLength:"1" maxLength:"191" doc:"The client or server id, or the user id the auth provider gives the account"`
	Note string `json:"note,omitempty" maxLength:"255" doc:"Why, for whoever reads the list later"`
}

type ZeroRatingInfo struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// Name is the client's or server's.
	Name string `json:"name,omitempty"`
	Note string `json:"note,omitempty"`
	// CreatedBy is the user who set it, empty for a credential without one.
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at"`
}

type ListZeroRatingsResponse struct {
	ZeroRatings []ZeroRatingInfo `json:"zero_ratings"`
}

// ListServersResponse is returned by the server listing endpoint.
type ListServersResponse struct {
	Servers []ServerInfo `json:"servers"`
}

// --- server discovery ---

// DiscoveredServer is a connected server an agent may attach to or dial. Any
// authenticated agent can read it, so it carries only an id and endpoints.
type DiscoveredServer struct {
	ID        string     `json:"id"`
	Endpoints []Endpoint `json:"endpoints"`
}

// DiscoverServersResponse is returned by the server discovery endpoint.
type DiscoverServersResponse struct {
	Servers []DiscoveredServer `json:"servers"`
}

// --- auth DTOs ---

// AuthMethod is one way to obtain credentials for a tower.
type AuthMethod struct {
	// Kind is "password", "oauth2" or "token".
	Kind string `json:"kind"`
	// Issuer is the OIDC issuer for kind "oauth2". Endpoints are discovered from it.
	Issuer string `json:"issuer,omitempty"`
	// ClientID is the OAuth2 client to sign in with. /v1/auth/methods gives the web
	// UI's client, /v1/client-auth/methods the public mole-client (PKCE, loopback
	// redirect).
	ClientID      string             `json:"client_id,omitempty"`
	Scopes        []string           `json:"scopes,omitempty"`
	RequestInputs []AuthRequestInput `json:"request_inputs,omitempty"`
}

type AuthRequestInput struct {
	Header string `json:"header"`
	// Name is a short handle a CLI accepts in place of the header (--input name=VALUE).
	Name        string `json:"name,omitempty"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Description string `json:"description,omitempty"`
	EmptyLabel  string `json:"empty_label,omitempty"`
	Required    bool   `json:"required,omitempty"`
	// ChoicesPath is the tower endpoint listing the values the signed-in caller may
	// pick. It needs the caller's credential.
	ChoicesPath string `json:"choices_path,omitempty"`
}

// AuthInputChoice is one value a caller may give a request input.
type AuthInputChoice struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// AuthInputChoicesResponse lists the values the caller may give a request input.
type AuthInputChoicesResponse struct {
	Choices []AuthInputChoice `json:"choices"`
}

// AuthMethodsResponse tells a client how to authenticate before it has credentials.
type AuthMethodsResponse struct {
	Provider string       `json:"provider"`
	Methods  []AuthMethod `json:"methods"`
	// TokenExchangePath is the tower endpoint a browser posts its authorization
	// code to. A browser must use it when the OAuth2 client is confidential, since
	// the secret lives on the tower. /v1/client-auth/methods never sets it.
	TokenExchangePath string `json:"token_exchange_path,omitempty"`
}

// TokenExchangeRequest carries an OAuth2 authorization code for the tower to
// exchange. RedirectURI must match the authorization request; Verifier is the
// PKCE code_verifier for a public client.
type TokenExchangeRequest struct {
	Code        string `json:"code" required:"true"`
	RedirectURI string `json:"redirect_uri" required:"true"`
	Verifier    string `json:"verifier,omitempty"`
}

// TokenExchangeResponse returns the exchanged token, used as a bearer credential.
type TokenExchangeResponse struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	// ExpiresIn is the access token lifetime in seconds, or 0 when unknown.
	ExpiresIn int `json:"expires_in,omitempty"`
}

// SignInRequest is a username/password credential exchange.
type SignInRequest struct {
	Username string `json:"username" required:"true"`
	Password string `json:"password" required:"true"`
}

// SignInResponse returns the issued bearer token.
type SignInResponse struct {
	Token string `json:"token"`
	// ExpiresIn is the token lifetime in seconds.
	ExpiresIn int `json:"expires_in"`
}

// PrincipalProfile is provider-neutral presentation data for the signed-in caller.
type PrincipalProfile struct {
	DisplayName string `json:"display_name,omitempty"`
	Username    string `json:"username,omitempty"`
	Email       string `json:"email,omitempty"`
	PictureURL  string `json:"picture_url,omitempty"`
}

// TowerInfoResponse reports what this tower is and how it is configured.
type TowerInfoResponse struct {
	Provider string `json:"provider"`
	// ExternalURL is the address agents reach this tower at, the value to give
	// --tower. Empty when not configured; fall back to the origin in use.
	ExternalURL string `json:"external_url,omitempty"`
	// ConsoleURL is where people manage their tunnels in a browser: the configured
	// console_url, else "/ui/" on this tower when it serves its own console, else empty
	// when there is none to open. A tower from before this field leaves it out (nil),
	// and its own address is the best guess.
	ConsoleURL *string `json:"console_url"`
	// AvailableProviders lists every provider compiled into this binary.
	AvailableProviders []string `json:"available_providers"`
	OwnerID            string   `json:"owner_id,omitempty"`
	// UserID is the acting user, when the provider resolves one.
	UserID  string            `json:"user_id,omitempty"`
	Profile *PrincipalProfile `json:"profile,omitempty"`
	// Admin reports whether the caller has global reach.
	Admin bool `json:"admin"`
	// UserManagement reports whether the active provider owns its accounts and can
	// administer them. False when identities live in an external issuer.
	UserManagement bool `json:"user_management"`
	// AccountAdmin reports whether the caller may administer those accounts.
	AccountAdmin bool `json:"account_admin"`
	// TokenManagement reports whether the active provider issues its own agent
	// tokens. False when credentials come from an external issuer.
	TokenManagement bool `json:"token_management"`
	// TokenAdmin reports whether the caller may administer those tokens.
	TokenAdmin bool `json:"token_admin"`
}

// --- agent token DTOs ---

// TokenInfo is an agent token as reported by the API. It carries no credential.
type TokenInfo struct {
	// ID identifies the token for revocation. It is not the credential.
	ID string `json:"id"`
	// OwnerID is the owner this token acts as. Empty for an admin token.
	OwnerID string `json:"owner_id,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	// Admin gives global reach, including registering servers and minting tokens.
	Admin bool `json:"admin"`
	// Label is an operator-facing note, e.g. which server this token is for.
	Label     string `json:"label,omitempty"`
	CreatedAt string `json:"created_at"`
	// Self marks the token that authenticated this request, which cannot be revoked
	// here.
	Self bool `json:"self,omitempty"`
}

// ListTokensResponse is returned by the token listing endpoint.
type ListTokensResponse struct {
	Tokens []TokenInfo `json:"tokens"`
}

// CreateTokenRequest mints an agent token.
type CreateTokenRequest struct {
	// OwnerID is the owner the token acts as. Empty defaults to the caller's own.
	// Required unless Admin: an ownerless non-admin token would match any other
	// ownerless caller.
	OwnerID string `json:"owner_id,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	// Label is an operator-facing note.
	Label string `json:"label,omitempty"`
	// Admin requests an administrative credential, which registering a server needs.
	Admin bool `json:"admin,omitempty"`
}

// CreateTokenResponse returns the minted token. Value is shown once and cannot
// be recovered.
type CreateTokenResponse struct {
	Token TokenInfo `json:"token"`
	Value string    `json:"value"`
}

// --- user DTOs ---

// UserInfo is a local account as reported by the API.
type UserInfo struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	// Admin grants global reach and the ability to administer accounts.
	Admin     bool   `json:"admin"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ListUsersResponse is returned by the user listing endpoint.
type ListUsersResponse struct {
	Users []UserInfo `json:"users"`
}

// CreateUserRequest creates a local account.
type CreateUserRequest struct {
	Username string `json:"username" required:"true" minLength:"1"`
	// Password must be at least 8 characters, matching the provider's own rule.
	Password string `json:"password" required:"true" minLength:"8"`
	Admin    bool   `json:"admin,omitempty"`
}

// SetUserPasswordRequest replaces an account's password and ends its sessions.
type SetUserPasswordRequest struct {
	Password string `json:"password" required:"true" minLength:"8"`
}

// SetUserAdminRequest grants or revokes admin on an account.
type SetUserAdminRequest struct {
	Admin bool `json:"admin"`
}

// --- traffic DTOs ---

// TrafficRow is one group of traffic. Only the grouped-by fields are set; Bucket is
// set when the query had a step.
type TrafficRow struct {
	Bucket        string `json:"bucket,omitempty" doc:"Start of the time bucket, RFC 3339"`
	TunnelID      string `json:"tunnel_id,omitempty"`
	ConsumerID    string `json:"consumer_id,omitempty"`
	ServerID      string `json:"server_id,omitempty"`
	OwnerID       string `json:"owner_id,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	Leg           string `json:"leg,omitempty"`
	Type          string `json:"type,omitempty" doc:"relayed: counted by a server. p2p: claimed by the exporting client, unverified"`
	Rating        string `json:"rating,omitempty" doc:"zero: relayed traffic an admin exempted from billing. standard: all the rest"`
	SrcIP         string `json:"src_ip,omitempty" doc:"Where the consumer connected from"`
	DstIP         string `json:"dst_ip,omitempty" doc:"The server address the consumer reached"`
	Protocol      string `json:"protocol,omitempty" doc:"tcp, or udp for WebRTC"`
	DenyReason    string `json:"deny_reason,omitempty"`
	BytesUp       uint64 `json:"bytes_up" doc:"Bytes from the consumer to the exporter"`
	BytesDown     uint64 `json:"bytes_down" doc:"Bytes from the exporter to the consumer"`
	StreamsOpened uint64 `json:"streams_opened"`
	StreamsDenied uint64 `json:"streams_denied" doc:"Consumer streams a server refused"`
}

// TrafficResponse is returned by the traffic query endpoint.
type TrafficResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
	Step string `json:"step,omitempty"`
	// Type is absent from a tower that predates it, which counts relayed traffic only.
	Type    string       `json:"type" doc:"What was counted: relayed, p2p or combined"`
	GroupBy []string     `json:"group_by"`
	Rows    []TrafficRow `json:"rows"`
}
