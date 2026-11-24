// Package protocol defines the wire types shared between the mole tower,
// clients and servers. It covers three concerns:
//
//  1. REST DTOs used by the huma/fiber control plane (registration, listing).
//  2. RPC signaling messages exchanged over the per-agent websocket channel.
//  3. The stream handshake sent on a freshly opened tunnel stream.
//
// The tower only ever signals; no tunnel bytes traverse it. Clients never listen --
// an exporting client dials a server and holds that session open, and the server opens
// streams back down it. Servers mesh with one another, so a consumer's entry server can
// forward to the server that holds the exporter's session. In peer-to-peer (direct)
// mode the tower relays only the ICE handshake and then leaves the byte path entirely.
package protocol

// Role identifies the kind of agent registering with the tower.
type Role string

const (
	// RoleClient is an edge agent: it may export tunnels and connect to
	// tunnels it owns.
	RoleClient Role = "client"
	// RoleServer is a server agent: it carries a relayed tunnel on a consumer's
	// behalf. Registering one requires an ADMIN credential, and reach across owners
	// comes from that credential rather than from the role.
	//
	// Servers MESH: one server forwards a session to another when the consumer's
	// entry server is not the server holding the exporter's session.
	RoleServer Role = "server"
)

// TunnelMode selects how a consumer's bytes travel to an exporting client.
//
// Neither mode has a consumer dial a client's listen address, because a client never
// listens: an edge agent behind NAT, in a container or on a laptop has no port anyone
// can reach. Both ends always dial OUT.
type TunnelMode = string

const (
	// ModeDirect is peer-to-peer, over WebRTC. Both peers dial out to the tower's
	// signaling channel, ICE negotiates a path between them, and no server sits in
	// the byte path -- the consumer's bytes reach the exporting client directly.
	//
	// It is an optimization, not a guarantee: when WebRTC is unavailable or ICE
	// cannot negotiate on either side, the session FALLS BACK to ModeRelayed. A
	// tunnel that connects beats one that would have been faster.
	ModeDirect TunnelMode = "direct"
	// ModeRelayed routes the bytes through a server, the only component with a
	// routable address. The exporting client holds one multiplexed outbound session
	// to that server; the server opens a stream back down it per consumer session and
	// bridges the two.
	//
	// It is the DEFAULT and the always-available path: it needs nothing of the
	// network beyond an outbound connection from each end. The tower still carries no
	// bytes.
	ModeRelayed TunnelMode = "relayed"
)

// --- REST DTOs ---

// RegisterClientRequest is sent by a client to register itself. If ID is non-empty
// the client is re-attaching with a previously issued identity.
//
// It carries no tunnels. A client is PROVISIONED by the tower: the tower holds the
// tunnel rows and answers registration with the assignment, so there is nothing for a
// client to declare. A request that could declare one would be a second authority,
// and a config file replayed on every restart would overwrite what an operator set in
// the console.
type RegisterClientRequest struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Ephemeral requests a consume-only client on a renewable lease, for a caller that
	// cannot be trusted to clean up after itself -- a browser tab above all.
	//
	// It is a REQUEST FOR LESS, which is why an ordinary client needs no flag to say
	// it is not ephemeral: the restricted form is the one that has to be asked for.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// RegisterClientResponse returns the issued client identity and the tunnels the
// tower holds for it.
//
// Tunnels is the client's full assignment, and the request had nothing to echo: every
// tunnel here was defined on the tower. That is what lets a client serve a tunnel
// appearing in no local config file -- the tower is the single source of truth, so
// registration is where the client learns what that truth is.
type RegisterClientResponse struct {
	ID      string             `json:"id"`
	Tunnels []TunnelAssignment `json:"tunnels"`
	// Lease is set for an ephemeral client and describes the deadline it must renew
	// against. Absent for an ordinary client, which has no lease to keep.
	Lease *Lease `json:"lease,omitempty"`
	// RPCTicket is a short-lived, one-time credential for opening this ephemeral
	// client's browser WebSocket without exposing the REST bearer credential.
	RPCTicket string `json:"rpc_ticket,omitempty"`
}

// Lease is the deadline an ephemeral client lives under.
//
// Both fields are sent because a client needs them for different things and
// deriving one from the other is what breaks under clock skew. ExpiresAt is an
// absolute instant the TOWER will judge against, so it is the honest statement of
// when the lease lapses. RenewAfter is a duration the client waits before renewing,
// which needs no agreement about the current time at all -- a browser whose clock is
// wrong by an hour still renews on schedule.
type Lease struct {
	// ExpiresAt is RFC3339, in UTC.
	ExpiresAt string `json:"expires_at"`
	// RenewAfterSeconds is how long to wait before renewing. It is comfortably
	// shorter than the lease itself, so a renewal may be missed entirely without the
	// lease lapsing.
	RenewAfterSeconds float64 `json:"renew_after_seconds"`
}

// RegisterServerRequest is sent by a server to register itself. If ID is
// non-empty the server is re-attaching with a previously issued identity.
type RegisterServerRequest struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Ephemeral registers a server whose identity lasts one run. It keeps no state
	// file, holds a lease the tower renews while its RPC socket is up, and deletes its
	// own row when it stops; a server that dies without doing so is reaped once the
	// lease lapses. Meant for a fleet the platform restarts at will (Kubernetes).
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// RegisterServerResponse returns the issued server identity.
type RegisterServerResponse struct {
	ID string `json:"id"`
}

// TunnelInfo is the tower's view of a registered tunnel, safe to expose to
// consumers. The client-local target is intentionally omitted.
type TunnelInfo struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	ClientID string     `json:"client_id"`
	Mode     TunnelMode `json:"mode"`
}

// TunnelAssignment is a tunnel as told to the CLIENT that serves it, and it carries
// the Target because that client is the party that has to dial it.
//
// It is separate from TunnelInfo for exactly that reason. TunnelInfo goes to
// CONSUMERS, who must never learn where a tunnel points; putting an optional Target
// on it would make the disclosure depend on remembering to clear a field. Two types
// make the audience the type's own business.
//
// The tower is the single source of truth for these: a client serves what it is
// assigned, and it never proposes one. Nothing here is persisted by the client.
type TunnelAssignment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Target is the client-local address to dial for this tunnel.
	Target string     `json:"target"`
	Mode   TunnelMode `json:"mode"`
	// ProxyProtocol is the PROXY protocol version the client sends the target before
	// a session's bytes, so the target sees the end user's address; empty sends none.
	ProxyProtocol ProxyProtocolVersion `json:"proxy_protocol,omitempty"`
}

// ProxyProtocolVersion is a PROXY protocol version a tunnel's target is sent, or empty
// for none.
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

// CreateTunnelRequest defines a tunnel on a client.
//
// The tower is the single source of truth, so this is the ONLY way a tunnel comes to
// exist, whether the caller is an operator in the console or someone running
// `mole tunnel add`: both write the same row. The client serves what it is assigned,
// and needs no local configuration for it.
type CreateTunnelRequest struct {
	// ClientID names the client that will serve this tunnel.
	ClientID string `json:"client_id" required:"true"`
	Name     string `json:"name" required:"true"`
	// Target is the client-local address to dial. It is the one field only the
	// deployment knows, and it never reaches a consumer.
	Target string `json:"target" required:"true"`
	// Mode defaults to "relayed" when empty, since that is the path that always works.
	Mode TunnelMode `json:"mode,omitempty"`
	// ProxyProtocol sends the target a PROXY protocol header ("v1" or "v2") carrying
	// the end user's address. Empty sends none; the target must expect one if set.
	ProxyProtocol ProxyProtocolVersion `json:"proxy_protocol,omitempty" enum:",v1,v2"`
}

// UpdateTunnelRequest edits a tunnel. Every field is optional; an omitted field is
// left as it is, so a caller changing one value cannot blank the others by accident.
type UpdateTunnelRequest struct {
	Name   *string     `json:"name,omitempty"`
	Target *string     `json:"target,omitempty"`
	Mode   *TunnelMode `json:"mode,omitempty"`
	// ProxyProtocol sets the PROXY protocol version, "" turning it off.
	ProxyProtocol *ProxyProtocolVersion `json:"proxy_protocol,omitempty" enum:",v1,v2"`
}

// TunnelDetail is a tunnel as reported to whoever may MANAGE it, and it carries the
// Target because managing a tunnel means seeing and setting where it points.
//
// It is distinct from TunnelInfo, which goes to consumers and must never carry a
// target. Authorization decides which of the two a caller receives.
type TunnelDetail struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	ClientID string     `json:"client_id"`
	Target   string     `json:"target"`
	Mode     TunnelMode `json:"mode"`
	// ProxyProtocol is the PROXY protocol version the target is sent, or empty.
	ProxyProtocol ProxyProtocolVersion `json:"proxy_protocol,omitempty"`
}

type TunnelOwnership struct {
	TunnelID string     `json:"tunnel_id"`
	OwnerID  string     `json:"owner_id"`
	Owned    bool       `json:"owned"`
	Name     string     `json:"name"`
	Mode     TunnelMode `json:"mode"`
}

// --- management DTOs ---
//
// These back the management UI. They are owner-scoped exactly like the tunnel
// endpoints: a caller sees its own resources, and an admin sees all of them.

// ClientInfo is the tower's view of a registered client. OwnerID is included so a
// management view can group resources by owner; it is only ever populated for
// callers with global reach, since an owner-scoped caller already knows its own.
type ClientInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ReportedName is the name the client itself last registered with -- its --name,
	// or its host name when none was given. Name differs from it once someone renames
	// the client, and Renamed says so.
	ReportedName string `json:"reported_name,omitempty"`
	Renamed      bool   `json:"renamed,omitempty"`
	OwnerID      string `json:"owner_id,omitempty"`
	Connected    bool   `json:"connected"`
	// TunnelCount is how many tunnels this client currently exports.
	TunnelCount int `json:"tunnel_count"`
	// ServerID is the server this client holds its exporting session to, empty when
	// it is not attached. It changes as the tower moves clients between servers.
	ServerID string `json:"server_id,omitempty"`
	// Ephemeral marks a consume-only client living on a renewable lease. An operator
	// reading this list mid-incident needs to tell the two apart: an ephemeral client
	// that vanished between refreshes is a closed browser tab, not an outage.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// ExpiresAt is when this client's lease lapses (RFC3339, UTC). Empty for an
	// ordinary client, which has no lease.
	ExpiresAt string `json:"expires_at,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// UpdateClientRequest renames a client. The name sticks across the client's
// reconnects, which would otherwise put back the name it reports; an empty name drops
// the rename and returns to the reported one.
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
	// Endpoints are the tunnel endpoints this server advertises while connected,
	// one per transport it has open. A server may offer several, and a consumer uses
	// whichever it also supports.
	Endpoints   []Endpoint `json:"endpoints,omitempty"`
	Maintenance bool       `json:"maintenance"`
	// Draining is set while a stopping server hands its clients to the others.
	Draining bool `json:"draining,omitempty"`
	// AllowIngress is set while this server takes clients coming into the mesh: it
	// did not announce ServerConfig.AllowIngress false, and advertises an endpoint for
	// clients. Only such a server is discovered, attached to, or sent evicted clients
	// (when it is also out of maintenance and not draining); one without ingress is an
	// internal mesh hop that only other servers reach.
	AllowIngress bool `json:"allow_ingress"`
	// Public is set when users are shown this server, which is when it allows
	// ingress. Users see public servers only, with only the endpoints clients may
	// use; the rest only callers with global reach (an admin or M2M) see.
	Public bool `json:"public"`
	// Clients is how many exporting clients hold a session to this server, the load
	// the tower balances.
	Clients int `json:"clients"`
	// Ephemeral marks a server whose identity lasts one run; see
	// RegisterServerRequest.Ephemeral.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// PeerURL is where other servers reach this one directly; see
	// AnnouncePayload.PeerURL. Only reported to callers with global reach.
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

// ListServersResponse is returned by the server listing endpoint.
type ListServersResponse struct {
	Servers []ServerInfo `json:"servers"`
}

// --- server discovery ---

// DiscoveredServer is a connected server an agent may attach to or dial.
//
// It carries only an id and the endpoints to dial: no owner, no name, nothing about
// the deployment. That is deliberate -- this endpoint is readable by any authenticated
// agent, because an exporting client MUST be able to find a server to hold its session
// to, and servers are usually owned by the operator rather than by the client's owner.
// The addresses are the deployment's public ingress, not secrets.
type DiscoveredServer struct {
	ID string `json:"id"`
	// Endpoints are the ways to reach this server, one per transport it has open.
	Endpoints []Endpoint `json:"endpoints"`
}

// DiscoverServersResponse is returned by the server discovery endpoint.
type DiscoverServersResponse struct {
	Servers []DiscoveredServer `json:"servers"`
}

// --- auth DTOs ---

// AuthMethod describes one way to obtain credentials for a tower.
type AuthMethod struct {
	// Kind is "password", "oauth2" or "token".
	Kind string `json:"kind"`
	// Issuer is the OIDC issuer for kind "oauth2"; endpoints are discovered from it
	// rather than being enumerated here.
	Issuer string `json:"issuer,omitempty"`
	// ClientID is the OAuth2 client to sign in with. From /v1/auth/methods it is the
	// web UI's: when the tower advertises TokenExchangePath it is confidential, and the
	// browser hands its code to the tower, which holds the secret. From
	// /v1/client-auth/methods it is the mole-client, a public client a mole client
	// drives itself with PKCE and a loopback redirect.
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
	// ChoicesPath, when set, is the tower endpoint that lists the values the signed-in
	// caller may pick for this input; it needs the caller's credential.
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
	// TokenExchangePath, when set, is the tower endpoint a browser posts its
	// authorization code to so the tower completes the OAuth2 code exchange
	// server-side. A browser MUST use it when the deployment's OAuth2 client is
	// confidential (the client secret a browser cannot hold lives on the tower);
	// a public-client deployment may still offer it, and the browser may exchange
	// the code itself instead. /v1/client-auth/methods never sets it: a mole client
	// signs in with the mole-client and exchanges its own code.
	TokenExchangePath string `json:"token_exchange_path,omitempty"`
}

// TokenExchangeRequest carries an OAuth2 authorization code for the tower to
// exchange on the caller's behalf. RedirectURI must match the one the authorization
// request used; Verifier is the PKCE code_verifier for a public client.
type TokenExchangeRequest struct {
	Code        string `json:"code" required:"true"`
	RedirectURI string `json:"redirect_uri" required:"true"`
	Verifier    string `json:"verifier,omitempty"`
}

// TokenExchangeResponse returns the token produced by the exchange, for the caller
// to use as a bearer credential.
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

// TowerInfoResponse reports what this tower is and how it is configured. It lets a
// management UI adapt to the deployment: which auth provider is active, and which
// providers were compiled into the binary at all.
type TowerInfoResponse struct {
	// Provider is the active auth provider's name.
	Provider string `json:"provider"`
	// ExternalURL is the address agents reach this tower at, when the deployment has
	// stated one. It is what a `--tower` flag should be given, so the UI can offer a
	// command an operator can actually copy.
	//
	// Empty means the deployment did not configure it, and a caller should fall back
	// to the origin it is already talking to.
	ExternalURL string `json:"external_url,omitempty"`
	// AvailableProviders lists every provider compiled into this binary.
	AvailableProviders []string `json:"available_providers"`
	// OwnerID is the calling principal's owner.
	OwnerID string `json:"owner_id,omitempty"`
	// UserID is the acting user, when the provider resolves one.
	UserID string `json:"user_id,omitempty"`
	// Profile is normalized presentation data when the provider resolves any.
	Profile *PrincipalProfile `json:"profile,omitempty"`
	// Admin reports whether the caller has global reach.
	Admin bool `json:"admin"`
	// UserManagement reports whether the active provider owns its accounts and can
	// administer them, so a UI knows whether to offer the users section at all.
	// False for a deployment whose identities live in an external issuer.
	UserManagement bool `json:"user_management"`
	// AccountAdmin reports whether the caller may administer those accounts.
	AccountAdmin bool `json:"account_admin"`
	// TokenManagement reports whether the active provider issues its own agent
	// tokens and can administer them, so a UI knows whether to offer the tokens
	// section. False for a deployment whose credentials come from an external issuer.
	TokenManagement bool `json:"token_management"`
	// TokenAdmin reports whether the caller may administer those tokens.
	TokenAdmin bool `json:"token_admin"`
}

// --- agent token DTOs ---
//
// These administer the long-lived credentials agents authenticate with. A token
// value appears in exactly one place -- CreateTokenResponse -- and nowhere else,
// because a listing that returned credentials would let anyone who can read it
// impersonate every agent.

// TokenInfo is an agent token as reported by the API. It carries no credential.
type TokenInfo struct {
	// ID identifies the token for revocation. It is not the credential.
	ID string `json:"id"`
	// OwnerID is the owner this token acts as. Empty for an admin token that owns
	// nothing, whose reach comes from being admin.
	OwnerID string `json:"owner_id,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	// Admin marks an administrative credential: global reach, and the operations
	// that require it (registering a server, minting tokens).
	Admin bool `json:"admin"`
	// Label is an operator-facing note, e.g. which server this token is for.
	Label     string `json:"label,omitempty"`
	CreatedAt string `json:"created_at"`
	// Self marks the token that authenticated this request, so a UI can show why it
	// cannot be revoked here rather than offering a control that will fail.
	Self bool `json:"self,omitempty"`
}

// ListTokensResponse is returned by the token listing endpoint.
type ListTokensResponse struct {
	Tokens []TokenInfo `json:"tokens"`
}

// CreateTokenRequest mints an agent token.
type CreateTokenRequest struct {
	// OwnerID is the owner the token acts as. Required unless Admin, because a
	// non-admin token with no owner would own nothing and could be matched by any
	// other ownerless caller. Empty defaults to the caller's own owner.
	OwnerID string `json:"owner_id,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	// Label is an operator-facing note. Strongly encouraged: it is what makes a
	// listing actionable when deciding which token to revoke.
	Label string `json:"label,omitempty"`
	// Admin requests an administrative credential. Registering a server requires it,
	// which is the common reason to mint one.
	Admin bool `json:"admin,omitempty"`
}

// CreateTokenResponse returns the minted token. Value is shown ONCE: nothing
// recovers it afterwards, so a caller that loses it must mint another.
type CreateTokenResponse struct {
	Token TokenInfo `json:"token"`
	// Value is the credential itself.
	Value string `json:"value"`
}

// --- user DTOs ---
//
// These describe local accounts for an administrator. None of them carries a
// password hash in either direction.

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

// SetUserPasswordRequest replaces an account's password. Doing so also ends that
// account's existing sessions.
type SetUserPasswordRequest struct {
	Password string `json:"password" required:"true" minLength:"8"`
}

// SetUserAdminRequest grants or revokes admin on an account.
type SetUserAdminRequest struct {
	Admin bool `json:"admin"`
}

// --- traffic DTOs ---

// TrafficRow is one group of relayed traffic. Only the fields the query grouped by
// are set; Bucket is set when the query had a step.
type TrafficRow struct {
	Bucket        string `json:"bucket,omitempty" doc:"Start of the time bucket, RFC 3339"`
	TunnelID      string `json:"tunnel_id,omitempty"`
	ConsumerID    string `json:"consumer_id,omitempty"`
	ServerID      string `json:"server_id,omitempty"`
	OwnerID       string `json:"owner_id,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	Leg           string `json:"leg,omitempty"`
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
	From    string       `json:"from"`
	To      string       `json:"to"`
	Step    string       `json:"step,omitempty"`
	GroupBy []string     `json:"group_by"`
	Rows    []TrafficRow `json:"rows"`
}
