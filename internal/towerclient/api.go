package towerclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// RegisterClient registers (or re-attaches) a client, and returns the tunnel
// assignment the tower holds for it.
func (r *REST) RegisterClient(ctx context.Context, req protocol.RegisterClientRequest) (protocol.RegisterClientResponse, error) {
	var resp protocol.RegisterClientResponse
	err := r.do(ctx, http.MethodPost, "/v1/clients", req, &resp)
	return resp, err
}

// RegisterServer registers (or re-attaches) a server.
func (r *REST) RegisterServer(ctx context.Context, req protocol.RegisterServerRequest) (protocol.RegisterServerResponse, error) {
	var resp protocol.RegisterServerResponse
	err := r.do(ctx, http.MethodPost, "/v1/servers", req, &resp)
	return resp, err
}

// ListTunnels returns the tunnels the caller is allowed to reach.
func (r *REST) ListTunnels(ctx context.Context, query string) (protocol.ListTunnelsResponse, error) {
	var resp protocol.ListTunnelsResponse
	path := "/v1/tunnels"
	if query != "" {
		path += "?q=" + query
	}
	err := r.do(ctx, http.MethodGet, path, nil, &resp)
	return resp, err
}

// GetTunnel returns a single tunnel by id, if the caller can reach it.
func (r *REST) GetTunnel(ctx context.Context, id string) (protocol.TunnelInfo, error) {
	var resp protocol.TunnelInfo
	err := r.do(ctx, http.MethodGet, "/v1/tunnels/"+url.PathEscape(id), nil, &resp)
	return resp, err
}

// GetTunnelConfig returns a tunnel including its target, for a caller that may manage
// it. GetTunnel answers with the consumer's view, which carries no target.
func (r *REST) GetTunnelConfig(ctx context.Context, id string) (protocol.TunnelDetail, error) {
	var resp protocol.TunnelDetail
	err := r.do(ctx, http.MethodGet, "/v1/tunnels/"+url.PathEscape(id)+"/config", nil, &resp)
	return resp, err
}

// CreateTunnel defines a tunnel on a client. The tower stores it and pushes the
// assignment to the client; nothing is written locally.
func (r *REST) CreateTunnel(ctx context.Context, req protocol.CreateTunnelRequest) (protocol.TunnelDetail, error) {
	var resp protocol.TunnelDetail
	err := r.do(ctx, http.MethodPost, "/v1/tunnels", req, &resp)
	return resp, err
}

// UpdateTunnel edits a tunnel's name, target or mode. Omitted fields are left alone.
func (r *REST) UpdateTunnel(ctx context.Context, id string, req protocol.UpdateTunnelRequest) (protocol.TunnelDetail, error) {
	var resp protocol.TunnelDetail
	err := r.do(ctx, http.MethodPatch, "/v1/tunnels/"+url.PathEscape(id), req, &resp)
	return resp, err
}

// DeleteTunnel removes a tunnel.
func (r *REST) DeleteTunnel(ctx context.Context, id string) error {
	return r.do(ctx, http.MethodDelete, "/v1/tunnels/"+url.PathEscape(id), nil, nil)
}

// ListServers returns the servers the caller can see; a server's admin credential
// sees all of them, peer URLs included.
func (r *REST) ListServers(ctx context.Context) (protocol.ListServersResponse, error) {
	var resp protocol.ListServersResponse
	err := r.do(ctx, http.MethodGet, "/v1/servers?limit=0", nil, &resp)
	return resp, err
}

// DeleteServer removes a server. An ephemeral server calls it on itself once it has
// drained, so a stopped server is not left listed as disconnected.
func (r *REST) DeleteServer(ctx context.Context, id string) error {
	return r.do(ctx, http.MethodDelete, "/v1/servers/"+url.PathEscape(id), nil, nil)
}

// RenameClient gives a client a name that holds across its reconnects. An empty name
// returns it to the one the client reports.
func (r *REST) RenameClient(ctx context.Context, id, name string) (protocol.ClientInfo, error) {
	var resp protocol.ClientInfo
	err := r.do(ctx, http.MethodPatch, "/v1/clients/"+url.PathEscape(id), protocol.UpdateClientRequest{Name: &name}, &resp)
	return resp, err
}

// DeleteClient removes a client and the tunnels it serves. An ephemeral agent calls it
// on itself.
func (r *REST) DeleteClient(ctx context.Context, id string) error {
	return r.do(ctx, http.MethodDelete, "/v1/clients/"+url.PathEscape(id), nil, nil)
}

// ListClients returns the clients the caller can see.
func (r *REST) ListClients(ctx context.Context, query string) (protocol.ListClientsResponse, error) {
	var resp protocol.ListClientsResponse
	path := "/v1/clients"
	if query != "" {
		path += "?q=" + url.QueryEscape(query)
	}
	err := r.do(ctx, http.MethodGet, path, nil, &resp)
	return resp, err
}

func (r *REST) SetServerMaintenance(ctx context.Context, id string, maintenance bool) (protocol.ServerMaintenanceResponse, error) {
	var resp protocol.ServerMaintenanceResponse
	err := r.do(ctx, http.MethodPut, "/v1/servers/"+url.PathEscape(id)+"/maintenance",
		protocol.SetServerMaintenanceRequest{Maintenance: maintenance}, &resp)
	return resp, err
}

// ListZeroRatings returns who is exempt from relay billing. Requires an admin credential,
// like the two calls below.
func (r *REST) ListZeroRatings(ctx context.Context) (protocol.ListZeroRatingsResponse, error) {
	var resp protocol.ListZeroRatingsResponse
	err := r.do(ctx, http.MethodGet, "/v1/zero-ratings", nil, &resp)
	return resp, err
}

// SetZeroRating exempts a client, server or user from relay billing.
func (r *REST) SetZeroRating(ctx context.Context, req protocol.SetZeroRatingRequest) (protocol.ZeroRatingInfo, error) {
	var resp protocol.ZeroRatingInfo
	err := r.do(ctx, http.MethodPut, "/v1/zero-ratings", req, &resp)
	return resp, err
}

// DeleteZeroRating ends an exemption.
func (r *REST) DeleteZeroRating(ctx context.Context, kind, id string) error {
	return r.do(ctx, http.MethodDelete, "/v1/zero-ratings?"+url.Values{"kind": {kind}, "id": {id}}.Encode(), nil, nil)
}

// AuthMethods asks the tower how a caller is expected to authenticate. It is a
// public endpoint, so it works before any credential exists.
func (r *REST) AuthMethods(ctx context.Context) (protocol.AuthMethodsResponse, error) {
	var resp protocol.AuthMethodsResponse
	err := r.do(ctx, http.MethodGet, "/v1/auth/methods", nil, &resp)
	return resp, err
}

// ClientAuthMethods asks the tower how a mole client signs in. It is public like
// AuthMethods, and kept apart from it: the web UI's sign-in is not a mole client's.
func (r *REST) ClientAuthMethods(ctx context.Context) (protocol.AuthMethodsResponse, error) {
	var resp protocol.AuthMethodsResponse
	err := r.do(ctx, http.MethodGet, "/v1/client-auth/methods", nil, &resp)
	return resp, err
}

// InputChoices lists the values the caller may give a sign-in request input, from
// the ChoicesPath the tower advertised for it.
func (r *REST) InputChoices(ctx context.Context, choicesPath string) (protocol.AuthInputChoicesResponse, error) {
	var resp protocol.AuthInputChoicesResponse
	err := r.do(ctx, http.MethodGet, choicesPath, nil, &resp)
	return resp, err
}

// SignIn exchanges a username and password for a session token.
func (r *REST) SignIn(ctx context.Context, username, password string) (protocol.SignInResponse, error) {
	var resp protocol.SignInResponse
	err := r.do(ctx, http.MethodPost, "/v1/auth/signin",
		protocol.SignInRequest{Username: username, Password: password}, &resp)
	return resp, err
}

// SignOut revokes the credential this client authenticates with.
func (r *REST) SignOut(ctx context.Context) error {
	return r.do(ctx, http.MethodPost, "/v1/auth/signout", nil, nil)
}

// CreateUser adds a local account. It requires an admin credential.
func (r *REST) CreateUser(ctx context.Context, req protocol.CreateUserRequest) (protocol.UserInfo, error) {
	var resp protocol.UserInfo
	err := r.do(ctx, http.MethodPost, "/v1/users", req, &resp)
	return resp, err
}

// TowerInfo describes the tower and the calling principal.
func (r *REST) TowerInfo(ctx context.Context) (protocol.TowerInfoResponse, error) {
	var resp protocol.TowerInfoResponse
	err := r.do(ctx, http.MethodGet, "/v1/info", nil, &resp)
	return resp, err
}

// DiscoverServers returns the connected servers an agent may attach to.
func (r *REST) DiscoverServers(ctx context.Context) (protocol.DiscoverServersResponse, error) {
	var resp protocol.DiscoverServersResponse
	err := r.do(ctx, http.MethodGet, "/v1/servers/discover", nil, &resp)
	return resp, err
}

// PickServer returns a server for an exporting client to hold its session to.
// preferred, the server the tower asked this client to move to, wins while it is
// listed. Otherwise the first wins, because the tower lists the least loaded first.
func (r *REST) PickServer(ctx context.Context, preferred string) (protocol.DiscoveredServer, error) {
	resp, err := r.DiscoverServers(ctx)
	if err != nil {
		return protocol.DiscoveredServer{}, err
	}
	if preferred != "" {
		for _, srv := range resp.Servers {
			if srv.ID == preferred && len(srv.Endpoints) > 0 {
				return srv, nil
			}
		}
	}
	for _, srv := range resp.Servers {
		if len(srv.Endpoints) > 0 {
			return srv, nil
		}
	}
	return protocol.DiscoveredServer{}, fmt.Errorf("towerclient: no server is available to carry the tunnel")
}

// QueryTraffic sums traffic the caller can see. params are the query string of
// GET /v1/traffic: from, to, step, group_by, leg, type and the id filters.
func (r *REST) QueryTraffic(ctx context.Context, params url.Values) (protocol.TrafficResponse, error) {
	var resp protocol.TrafficResponse
	path := "/v1/traffic"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	err := r.do(ctx, http.MethodGet, path, nil, &resp)
	return resp, err
}
