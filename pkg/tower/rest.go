package tower

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/id"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
)

func (s *Server) registerRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "register-client",
		Method:      http.MethodPost,
		Path:        "/v1/clients",
		Summary:     "Register a client and receive its tunnel assignment",
		Tags:        []string{"clients"},
	}, s.handleRegisterClient)

	huma.Register(api, huma.Operation{
		OperationID: "register-server",
		Method:      http.MethodPost,
		Path:        "/v1/servers",
		Summary:     "Register a server",
		Tags:        []string{"servers"},
	}, s.handleRegisterServer)

	huma.Register(api, huma.Operation{
		OperationID: "discover-servers",
		Method:      http.MethodGet,
		Path:        "/v1/servers/discover",
		Summary:     "Discover connected servers an agent can attach to",
		Tags:        []string{"servers"},
	}, s.handleDiscoverServers)

	huma.Register(api, huma.Operation{
		OperationID: "list-tunnels",
		Method:      http.MethodGet,
		Path:        "/v1/tunnels",
		Summary:     "List tunnels reachable by the caller",
		Tags:        []string{"tunnels"},
	}, s.handleListTunnels)

	huma.Register(api, huma.Operation{
		OperationID: "get-tunnel",
		Method:      http.MethodGet,
		Path:        "/v1/tunnels/{id}",
		Summary:     "Get a single tunnel the caller can reach",
		Tags:        []string{"tunnels"},
	}, s.handleGetTunnel)
}

// --- register client ---

type registerClientInput struct {
	Body protocol.RegisterClientRequest
}

type registerClientOutput struct {
	Body protocol.RegisterClientResponse
}

func (s *Server) handleRegisterClient(ctx context.Context, in *registerClientInput) (*registerClientOutput, error) {
	p := principalFromContext(ctx)
	if !p.Admin && p.OwnerID == "" {
		return nil, huma.Error403Forbidden("select an owner scope before registering a client")
	}

	// The tower allocates client ids. An id it never issued is refused: a self-asserted
	// id would let a client claim another owner's assignment, targets included.
	clientID := strings.TrimSpace(in.Body.ID)
	newClient := clientID == ""
	if in.Body.Ephemeral && clientID != "" {
		return nil, huma.Error400BadRequest("an ephemeral client cannot request an explicit id")
	}
	// A rename stands over the name the client reports.
	name := in.Body.Name
	var existing model.Client
	if clientID == "" {
		clientID = id.NewClientID()
	} else {
		// authorizeMutation passes an admin without looking, so existence is checked here:
		// no credential may create a row at an id of its choosing.
		if err := s.db.WithContext(ctx).Where("id = ?", clientID).First(&existing).Error; err != nil {
			return nil, huma.Error404NotFound("no such client")
		}
		if err := s.authorizeMutation(ctx, p, ownership.KindClient, clientID); err != nil {
			return nil, err
		}
		if existing.Ephemeral {
			return nil, huma.Error409Conflict("an ephemeral client identity cannot be re-registered as ordinary")
		}
		if existing.Renamed {
			name = existing.Name
		}
	}
	// Only a new client counts against the owner's limit. Re-registration happens on
	// every reconnect and must keep working after the limit is lowered.
	if newClient {
		if err := s.checkCreateLimit(ctx, p, p.OwnerID, ownership.KindClient); err != nil {
			return nil, err
		}
	}
	out := protocol.RegisterClientResponse{ID: clientID}
	var expiresAt *time.Time
	if in.Body.Ephemeral {
		deadline, lease := s.newEphemeralLease(time.Now())
		expiresAt = deadline
		out.Lease = &lease
	}

	// The client row is written first and the ownership store told once that succeeds.
	// A store failure is returned and the caller retries; registration is idempotent.
	clientRes := ownership.Resource{
		Kind:    ownership.KindClient,
		ID:      clientID,
		OwnerID: p.OwnerID,
		Name:    name,
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		client := model.Client{
			ID:           clientID,
			OwnerID:      p.OwnerID,
			Name:         name,
			ReportedName: in.Body.Name,
			Ephemeral:    in.Body.Ephemeral,
			ExpiresAt:    expiresAt,
		}
		if newClient {
			if err := tx.Create(&client).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&model.Client{ID: clientID}).Updates(map[string]any{
			"owner_id":      client.OwnerID,
			"name":          client.Name,
			"reported_name": client.ReportedName,
			"ephemeral":     client.Ephemeral,
			"expires_at":    client.ExpiresAt,
		}).Error; err != nil {
			return err
		}

		// Registering writes no tunnel. The tower's rows are the authority, so a client
		// restarting with a stale config cannot undo a target set in the console. Tunnels
		// are written only through POST, PATCH and DELETE /v1/tunnels.

		// Registration is when a client learns its assignment.
		assigned, err := s.assignmentFor(ctx, tx, clientID)
		if err != nil {
			return err
		}
		out.Tunnels = assigned
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("persist client", err)
	}

	// No tunnel gains or loses an ownership record here.
	if err := s.recordOwnership(ctx, p, nil, []ownership.Resource{clientRes}); err != nil {
		return nil, huma.Error500InternalServerError("record ownership", err)
	}
	if in.Body.Ephemeral {
		rpcTicket, err := s.rpcTickets.issue("client", clientID, rpcIdentity{userID: p.UserID, admin: p.Admin})
		if err != nil {
			return nil, huma.Error500InternalServerError("issue RPC ticket", err)
		}
		out.RPCTicket = rpcTicket
	}
	return &registerClientOutput{Body: out}, nil
}

// recordOwnership withdraws the records of replaced resources and registers the new
// ones. A principal with no owner id records nothing: the store rejects an empty
// owner, and such resources stay reachable only by admins.
func (s *Server) recordOwnership(ctx context.Context, p auth.Principal, stale []string, resources []ownership.Resource) error {
	if err := s.own.Unregister(ctx, ownership.KindTunnel, stale...); err != nil {
		return err
	}
	if p.OwnerID == "" {
		return nil
	}
	for _, r := range resources {
		if err := s.own.Register(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// --- register server ---

type registerServerInput struct {
	Body protocol.RegisterServerRequest
}

type registerServerOutput struct {
	Body protocol.RegisterServerResponse
}

// handleRegisterServer requires an admin: a server carries other owners' tunnels, so
// a tenant able to register one could grant itself reach over everyone. Mint a token
// per server with `mole-server tokens add --admin`.
func (s *Server) handleRegisterServer(ctx context.Context, in *registerServerInput) (*registerServerOutput, error) {
	p := principalFromContext(ctx)
	if !p.Admin {
		return nil, huma.Error403Forbidden("registering a server requires an admin credential")
	}
	serverID := strings.TrimSpace(in.Body.ID)
	// A server belongs to no owner: one taken from the registering admin's scope would
	// give that scope's members a claim on shared infrastructure.
	srv := model.Server{ID: serverID, Name: in.Body.Name}
	if serverID == "" {
		srv.ID = id.NewServerID()
		if in.Body.Ephemeral {
			now := time.Now().UTC()
			srv.Ephemeral = true
			srv.LastSeenAt = &now
		}
		if err := s.db.WithContext(ctx).Create(&srv).Error; err != nil {
			return nil, huma.Error500InternalServerError("persist server", err)
		}
	} else {
		var existing model.Server
		err := s.db.WithContext(ctx).Where("id = ?", serverID).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, huma.Error404NotFound("no such server")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("load server", err)
		}
		if err := s.db.WithContext(ctx).Model(&existing).Update("name", in.Body.Name).Error; err != nil {
			return nil, huma.Error500InternalServerError("persist server", err)
		}
		srv.OwnerID = existing.OwnerID
	}
	if err := s.recordOwnership(ctx, auth.Principal{OwnerID: srv.OwnerID}, nil, []ownership.Resource{{
		Kind:    ownership.KindServer,
		ID:      srv.ID,
		OwnerID: srv.OwnerID,
		Name:    in.Body.Name,
	}}); err != nil {
		return nil, huma.Error500InternalServerError("record ownership", err)
	}
	return &registerServerOutput{Body: protocol.RegisterServerResponse{ID: srv.ID}}, nil
}

// --- discover servers ---

type discoverServersOutput struct {
	Body protocol.DiscoverServersResponse
}

// handleDiscoverServers lists the connected servers with the endpoints to dial. Any
// authenticated agent may read it: an exporting client must find a server to attach
// to, and servers usually belong to the operator, not the client's owner. Servers
// are listed least loaded first, so clients taking the first one spread out.
func (s *Server) handleDiscoverServers(ctx context.Context, _ *struct{}) (*discoverServersOutput, error) {
	out := protocol.DiscoverServersResponse{}
	servers := s.hub.ingressServers()
	byLoad(servers, s.serverLoads(servers))
	for _, conn := range servers {
		// A server with no endpoint a client may use is left out.
		endpoints := conn.endpointsFor(protocol.RoleClient)
		if len(endpoints) == 0 {
			continue
		}
		out.Servers = append(out.Servers, protocol.DiscoveredServer{
			ID:        conn.id,
			Endpoints: endpoints,
		})
	}
	return &discoverServersOutput{Body: out}, nil
}

// --- list tunnels ---

type listTunnelsInput struct {
	Query   string `query:"q" doc:"Optional name filter"`
	OwnerID string `query:"owner_id" doc:"Only tunnels exported by clients belonging to this owner (project)"`
}

type listTunnelsOutput struct {
	Body protocol.ListTunnelsResponse
}

func (s *Server) handleListTunnels(ctx context.Context, in *listTunnelsInput) (*listTunnelsOutput, error) {
	p := principalFromContext(ctx)
	out := protocol.ListTunnelsResponse{}

	var tunnels []model.Tunnel
	if s.hasGlobalReach(ctx, p) {
		// Admins reach tunnels across every owner.
		q := s.db.Model(&model.Tunnel{})
		if in.Query != "" {
			q = q.Where("name LIKE ?", "%"+in.Query+"%")
		}
		if in.OwnerID != "" {
			// A tunnel is owned through the client that exports it.
			q = q.Where("client_id IN (?)", s.db.Model(&model.Client{}).Select("id").Where("owner_id = ?", in.OwnerID))
		}
		if err := q.Find(&tunnels).Error; err != nil {
			return nil, huma.Error500InternalServerError("list tunnels", err)
		}
	} else {
		p, ok := narrowToOwner(p, in.OwnerID)
		if !ok {
			return &listTunnelsOutput{Body: out}, nil
		}
		clientIDs, err := s.readableClientIDs(ctx, p, ownership.SearchParams{Query: in.Query})
		if err != nil {
			return nil, huma.Error500InternalServerError("list owned clients", err)
		}
		if len(clientIDs) == 0 {
			return &listTunnelsOutput{Body: out}, nil
		}
		if err := s.db.Where("client_id IN ?", clientIDs).Find(&tunnels).Error; err != nil {
			return nil, huma.Error500InternalServerError("list tunnels", err)
		}
	}

	for _, t := range tunnels {
		out.Tunnels = append(out.Tunnels, protocol.TunnelInfo{ID: t.ID, Name: t.Name, ClientID: t.ClientID, Mode: t.Mode, Protocol: t.Protocol, DirectOnly: t.DirectOnly})
	}
	return &listTunnelsOutput{Body: out}, nil
}

// --- get tunnel ---

type getTunnelInput struct {
	ID string `path:"id" doc:"Tunnel id"`
}

type getTunnelOutput struct {
	Body protocol.TunnelInfo
}

func (s *Server) handleGetTunnel(ctx context.Context, in *getTunnelInput) (*getTunnelOutput, error) {
	p := principalFromContext(ctx)

	var tunnel model.Tunnel
	if err := s.db.Where("id = ?", in.ID).First(&tunnel).Error; err != nil {
		// The same answer as for a tunnel the caller may not reach.
		return nil, huma.Error404NotFound("tunnel not found")
	}

	if !s.hasGlobalReach(ctx, p) {
		readable, err := s.resourceReadableBy(ctx, p, ownership.KindTunnel, tunnel.ID)
		if err != nil || !readable {
			return nil, huma.Error404NotFound("tunnel not found")
		}
	}

	return &getTunnelOutput{Body: protocol.TunnelInfo{
		ID:       tunnel.ID,
		Name:     tunnel.Name,
		ClientID: tunnel.ClientID,
		Mode:     tunnel.Mode,
		Protocol: tunnel.Protocol,

		DirectOnly: tunnel.DirectOnly,
	}}, nil
}

// hasGlobalReach reports whether the principal reaches resources across all owners.
// Only an admin does. Owning a registered server does not, or a tenant could grant
// itself reach by registering one.
func (s *Server) hasGlobalReach(_ context.Context, p auth.Principal) bool {
	return p.Admin
}

// narrowToOwner restricts an owner-scoped principal's reads to one owner. It reports
// false when the principal cannot read that owner, so filtering never widens what a
// caller sees. An empty ownerID changes nothing.
func narrowToOwner(p auth.Principal, ownerID string) (auth.Principal, bool) {
	if ownerID == "" {
		return p, true
	}
	if !slices.Contains(readableOwnerIDs(p), ownerID) {
		return p, false
	}
	p.OwnerID = ownerID
	p.ReadOwnerIDs = nil
	return p, true
}

func readableOwnerIDs(p auth.Principal) []string {
	if p.OwnerID != "" {
		return []string{p.OwnerID}
	}
	return p.ReadOwnerIDs
}

func (s *Server) readableClientIDs(ctx context.Context, p auth.Principal, params ownership.SearchParams) ([]string, error) {
	seen := map[string]struct{}{}
	for _, ownerID := range readableOwnerIDs(p) {
		clientIDs, err := s.own.ListOwnedClients(ctx, ownerID, params)
		if err != nil {
			return nil, err
		}
		for _, clientID := range clientIDs {
			seen[clientID] = struct{}{}
		}
	}
	clientIDs := make([]string, 0, len(seen))
	for clientID := range seen {
		clientIDs = append(clientIDs, clientID)
	}
	slices.Sort(clientIDs)
	return clientIDs, nil
}

func (s *Server) resourceReadableBy(ctx context.Context, p auth.Principal, kind ownership.Kind, id string) (bool, error) {
	for _, ownerID := range readableOwnerIDs(p) {
		owned, err := s.own.IsOwnedBy(ctx, ownerID, kind, id)
		if err != nil {
			return false, err
		}
		if owned {
			return true, nil
		}
	}
	return false, nil
}
