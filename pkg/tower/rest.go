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

// registerRoutes wires the huma REST operations onto the API.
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

	// The TOWER allocates a client id. A client either presents one the tower issued
	// earlier, or presents none and is issued one now.
	//
	// An id it was never issued is refused rather than created. Accepting one would make
	// the id self-asserted: a client could claim an id belonging to another owner and be
	// handed that client's tunnel assignment, targets included. It also turns a typo in a
	// state file into a silently-created phantom client, which reads as "my tunnels
	// disappeared" rather than as the mistake it is.
	clientID := strings.TrimSpace(in.Body.ID)
	newClient := clientID == ""
	if in.Body.Ephemeral && clientID != "" {
		return nil, huma.Error400BadRequest("an ephemeral client cannot request an explicit id")
	}
	// name is what the client is listed as: what it reports, unless someone renamed
	// it, in which case the rename stands until it is dropped.
	name := in.Body.Name
	var existing model.Client
	if clientID == "" {
		clientID = id.NewClientID()
	} else {
		// The row must EXIST. authorizeMutation alone is not enough: it lets an admin
		// through without looking, which for a create-or-update endpoint would mean an
		// admin credential could still conjure a row at an id of its choosing.
		if err := s.db.WithContext(ctx).Where("id = ?", clientID).First(&existing).Error; err != nil {
			return nil, huma.Error404NotFound("no such client")
		}
		// 404, not 403, for one the caller may not touch: whether a client id exists is
		// itself information, and this matches every other resource lookup.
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
	// Only a NEW client counts against the owner's limit. Re-registration happens on
	// every reconnect and must keep working for a client the owner already holds,
	// even after the limit was lowered beneath the current count.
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

	// The tower owns resource DATA (targets, modes, server wiring); the ownership
	// store owns the resource -> owner RELATION. Both must land together, so the
	// client row is written first and the store is only told about it once that
	// write succeeds. A store failure afterwards is reported to the caller, which
	// retries registration (it is idempotent).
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

		// Registering WRITES NO TUNNEL. Not a create, not an update, not a delete.
		//
		// The tower's rows are the only authority on which tunnels exist and where
		// they point, so a registering client has nothing to contribute: it is
		// provisioned, and a target an operator set in the console must not be
		// undone by a client restarting with a stale config.
		//
		// Tunnels are written through the management endpoints only -- POST, PATCH and
		// DELETE /v1/tunnels -- which is what the console and `mole tunnel add` call.

		// Answer with everything the tower holds for this client, which is what makes
		// registration the moment a client learns its assignment.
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

	// Only the client itself is registered: nothing else was created, and nothing was
	// removed, so no tunnel gains or loses an ownership record here.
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

// recordOwnership withdraws the ownership records for replaced resources and
// registers the newly created ones.
//
// An ownerless principal (an admin/service caller with no owner id) has nothing to
// record: there is no owner to attribute the resources to, and the store must
// reject an empty owner so unowned resources cannot be matched by another
// ownerless principal. Such resources stay reachable only via the admin bypass.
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

// handleRegisterServer registers a server. It requires ADMIN: a server carries other
// owners' tunnels, so a tenant able to register one could grant itself reach over
// everyone else. Mint a token per server with `mole-server tokens add --admin`.
func (s *Server) handleRegisterServer(ctx context.Context, in *registerServerInput) (*registerServerOutput, error) {
	p := principalFromContext(ctx)
	if !p.Admin {
		return nil, huma.Error403Forbidden("registering a server requires an admin credential")
	}
	serverID := strings.TrimSpace(in.Body.ID)
	// A server belongs to no owner. It carries every owner's tunnels, and an owner
	// taken from the registering admin's scope would hand that scope's members a claim
	// on shared infrastructure.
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

// handleDiscoverServers reports the connected servers, with the endpoints to dial.
//
// It is readable by ANY authenticated agent, unlike the owner-scoped /v1/servers. An
// exporting client cannot be reached at an address, so it must dial a server and hold
// that session open -- and it can only do that if it is allowed to discover one. Servers
// are normally owned by the deployment operator rather than by the client's owner, so
// owner-scoping this would leave every client unable to export.
//
// It discloses only ids and dialable addresses: the deployment's public ingress, which
// is not a secret. Attaching still proves nothing by itself -- a consumer is authorized
// by the tower-issued ticket, not by having reached the server.
//
// Servers are listed least loaded first, counting clients already being moved onto a
// server, so a client that takes the first one spreads the fleet rather than piling
// onto whichever server happened to be listed first.
func (s *Server) handleDiscoverServers(ctx context.Context, _ *struct{}) (*discoverServersOutput, error) {
	out := protocol.DiscoverServersResponse{}
	servers := s.hub.ingressServers()
	byLoad(servers, s.serverLoads(servers))
	for _, conn := range servers {
		// Discovery is how a client finds a server to attach to, so it lists only
		// what a client may use, and leaves out a server it could not reach at all.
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
		// Admins and servers reach ALL tunnels across every owner.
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
		out.Tunnels = append(out.Tunnels, protocol.TunnelInfo{ID: t.ID, Name: t.Name, ClientID: t.ClientID, Mode: t.Mode})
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
		// Do not distinguish "not found" from "not reachable" for non-admins.
		return nil, huma.Error404NotFound("tunnel not found")
	}

	// Admins can read any tunnel; other callers are limited to their readable owners.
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
	}}, nil
}

// hasGlobalReach reports whether the principal may read/reach resources across all
// owners. Only an admin does; owning a registered server deliberately does not, since
// that would let any tenant grant itself reach by registering one.
func (s *Server) hasGlobalReach(_ context.Context, p auth.Principal) bool {
	return p.Admin
}

// narrowToOwner restricts an owner-scoped principal's reads to one owner, for a
// listing filtered by owner_id. It reports false when the principal cannot read that
// owner at all, which the caller answers with an empty list: filtering never widens
// what a caller may see. An empty ownerID leaves the principal unchanged.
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
