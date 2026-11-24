package tower

// Management endpoints backing the admin UI.
//
// Every handler here is owner-scoped through the same seams the agent endpoints
// use: the Resolver supplies the calling principal, and the ownership Store decides
// which resources that principal may see. An admin sees every owner's resources;
// anyone else sees only their own. There is deliberately no separate "admin API key"
// path -- that would be a second, weaker way in.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
)

// registerManagementRoutes wires the management operations onto the API.
func (s *Server) registerManagementRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-tower-info",
		Method:      http.MethodGet,
		Path:        "/v1/info",
		Summary:     "Describe this tower and the calling principal",
		Tags:        []string{"management"},
	}, s.handleTowerInfo)

	huma.Register(api, huma.Operation{
		OperationID: "list-clients",
		Method:      http.MethodGet,
		Path:        "/v1/clients",
		Summary:     "List clients the caller can see",
		Tags:        []string{"management"},
	}, s.handleListClients)

	huma.Register(api, huma.Operation{
		OperationID: "update-client",
		Method:      http.MethodPatch,
		Path:        "/v1/clients/{id}",
		Summary:     "Rename a client",
		Tags:        []string{"management"},
	}, s.handleUpdateClient)

	huma.Register(api, huma.Operation{
		OperationID: "delete-client",
		Method:      http.MethodDelete,
		Path:        "/v1/clients/{id}",
		Summary:     "Delete a client and the tunnels it exports",
		Tags:        []string{"management"},
	}, s.handleDeleteClient)

	huma.Register(api, huma.Operation{
		OperationID: "list-servers",
		Method:      http.MethodGet,
		Path:        "/v1/servers",
		Summary:     "List servers the caller can see",
		Tags:        []string{"management"},
	}, s.handleListServers)

	huma.Register(api, huma.Operation{
		OperationID: "delete-server",
		Method:      http.MethodDelete,
		Path:        "/v1/servers/{id}",
		Summary:     "Delete a server",
		Tags:        []string{"management"},
	}, s.handleDeleteServer)

	huma.Register(api, huma.Operation{
		OperationID: "set-server-maintenance",
		Method:      http.MethodPut,
		Path:        "/v1/servers/{id}/maintenance",
		Summary:     "Put a server in or out of maintenance, evicting the clients attached to it",
		Tags:        []string{"management"},
	}, s.handleSetServerMaintenance)

	huma.Register(api, huma.Operation{
		OperationID: "delete-tunnel",
		Method:      http.MethodDelete,
		Path:        "/v1/tunnels/{id}",
		Summary:     "Delete a tunnel",
		Tags:        []string{"management"},
	}, s.handleDeleteTunnel)
}

// --- tower info ---

type towerInfoOutput struct {
	Body protocol.TowerInfoResponse
}

func (s *Server) handleTowerInfo(ctx context.Context, _ *struct{}) (*towerInfoOutput, error) {
	p := principalFromContext(ctx)
	// Capability, not provider name: the UI should ask "can accounts be managed
	// here", so it keeps working if another provider grows the same ability.
	_, userMgmt := s.provider.(auth.UserAdministrator)
	_, tokenMgmt := s.provider.(auth.TokenAdministrator)
	var profile *protocol.PrincipalProfile
	if p.Profile != (auth.Profile{}) {
		profile = &protocol.PrincipalProfile{
			DisplayName: p.Profile.DisplayName,
			Username:    p.Profile.Username,
			Email:       p.Profile.Email,
			PictureURL:  p.Profile.PictureURL,
		}
	}
	return &towerInfoOutput{Body: protocol.TowerInfoResponse{
		Provider:           s.activeProvider,
		ExternalURL:        s.cfg.ExternalURL,
		AvailableProviders: auth.Providers(),
		OwnerID:            p.OwnerID,
		UserID:             p.UserID,
		Profile:            profile,
		Admin:              s.hasGlobalReach(ctx, p),
		UserManagement:     userMgmt,
		AccountAdmin:       userMgmt && p.Admin,
		TokenManagement:    tokenMgmt,
		TokenAdmin:         tokenMgmt && p.Admin,
	}}, nil
}

// --- list clients ---

type listClientsInput struct {
	Query   string `query:"q" doc:"Optional name filter"`
	OwnerID string `query:"owner_id" doc:"Only clients belonging to this owner (project)"`
	Limit   int    `query:"limit" doc:"Maximum results (0 = no limit)"`
	Offset  int    `query:"offset" doc:"Results to skip"`
}

type listClientsOutput struct {
	Body protocol.ListClientsResponse
}

func (s *Server) handleListClients(ctx context.Context, in *listClientsInput) (*listClientsOutput, error) {
	p := principalFromContext(ctx)
	global := s.hasGlobalReach(ctx, p)

	var clients []model.Client
	q := s.db.WithContext(ctx).Model(&model.Client{})
	if !global {
		p, ok := narrowToOwner(p, in.OwnerID)
		if !ok {
			return &listClientsOutput{Body: protocol.ListClientsResponse{}}, nil
		}
		ids, err := s.readableClientIDs(ctx, p, ownership.SearchParams{
			Query: in.Query,
		})
		if err != nil {
			return nil, huma.Error500InternalServerError("list owned clients", err)
		}
		if len(ids) == 0 {
			return &listClientsOutput{Body: protocol.ListClientsResponse{}}, nil
		}
		q = q.Where("id IN ?", ids)
		q = applyPage(q, in.Limit, in.Offset)
	} else {
		if in.Query != "" {
			q = q.Where("name LIKE ?", "%"+in.Query+"%")
		}
		if in.OwnerID != "" {
			q = q.Where("owner_id = ?", in.OwnerID)
		}
		q = applyPage(q, in.Limit, in.Offset)
	}
	if err := q.Find(&clients).Error; err != nil {
		return nil, huma.Error500InternalServerError("list clients", err)
	}

	out := protocol.ListClientsResponse{}
	for _, c := range clients {
		out.Clients = append(out.Clients, s.clientInfo(ctx, c, global))
	}
	return &listClientsOutput{Body: out}, nil
}

// clientInfo reports a client row as the management API lists it.
func (s *Server) clientInfo(ctx context.Context, c model.Client, global bool) protocol.ClientInfo {
	var tunnelCount int64
	s.db.WithContext(ctx).Model(&model.Tunnel{}).Where("client_id = ?", c.ID).Count(&tunnelCount)
	conn, connected := s.hub.client(c.ID)
	info := protocol.ClientInfo{
		ID:           c.ID,
		Name:         c.Name,
		ReportedName: c.ReportedName,
		Renamed:      c.Renamed,
		Connected:    connected,
		TunnelCount:  int(tunnelCount),
		Ephemeral:    c.Ephemeral,
		CreatedAt:    c.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    c.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if c.ExpiresAt != nil {
		info.ExpiresAt = c.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	if connected {
		info.ServerID = conn.serverAttachment()
	}
	// Only disclose the owner to callers who can see across owners; an
	// owner-scoped caller already knows its own and gains nothing.
	if global {
		info.OwnerID = c.OwnerID
	}
	return info
}

// --- update client ---

type updateClientInput struct {
	ID   string `path:"id" doc:"Client id"`
	Body protocol.UpdateClientRequest
}

type updateClientOutput struct {
	Body protocol.ClientInfo
}

// handleUpdateClient renames a client. The client keeps reporting its own name on
// every reconnect, so the rename is pinned rather than written over that: an empty
// name unpins it and the client is listed under what it reports again.
func (s *Server) handleUpdateClient(ctx context.Context, in *updateClientInput) (*updateClientOutput, error) {
	p := principalFromContext(ctx)
	if err := s.authorizeMutation(ctx, p, ownership.KindClient, in.ID); err != nil {
		return nil, err
	}
	var c model.Client
	if err := s.db.WithContext(ctx).Where("id = ?", in.ID).First(&c).Error; err != nil {
		return nil, huma.Error404NotFound("not found")
	}
	if in.Body.Name != nil {
		name := strings.TrimSpace(*in.Body.Name)
		updates := map[string]any{"name": name, "renamed": true}
		if name == "" {
			// A row registered before names were reported apart has none to return
			// to; it keeps its name until the client next registers.
			updates = map[string]any{"renamed": false}
			if c.ReportedName != "" {
				updates["name"] = c.ReportedName
			}
		}
		if err := s.db.WithContext(ctx).Model(&model.Client{}).Where("id = ?", c.ID).
			Updates(updates).Error; err != nil {
			return nil, huma.Error500InternalServerError("rename client", err)
		}
		if err := s.db.WithContext(ctx).Where("id = ?", c.ID).First(&c).Error; err != nil {
			return nil, huma.Error500InternalServerError("reload client", err)
		}
	}
	return &updateClientOutput{Body: s.clientInfo(ctx, c, s.hasGlobalReach(ctx, p))}, nil
}

// --- list servers ---

type listServersInput struct {
	Query  string `query:"q" doc:"Optional name filter"`
	Limit  int    `query:"limit" doc:"Maximum results (0 = no limit)"`
	Offset int    `query:"offset" doc:"Results to skip"`
}

type listServersOutput struct {
	Body protocol.ListServersResponse
}

func (s *Server) handleListServers(ctx context.Context, in *listServersInput) (*listServersOutput, error) {
	p := principalFromContext(ctx)
	global := s.hasGlobalReach(ctx, p)

	q := s.db.WithContext(ctx).Model(&model.Server{})
	if !global {
		// Users see only public servers -- the ones a client can be given. Whether a
		// server is public is known only while it is connected, so a disconnected one
		// is hidden from them too.
		publicIDs := s.hub.ingressServerIDs()
		if len(publicIDs) == 0 {
			return &listServersOutput{Body: protocol.ListServersResponse{}}, nil
		}
		q = q.Where("id IN ?", publicIDs)
	}
	if in.Query != "" {
		q = q.Where("name LIKE ?", "%"+in.Query+"%")
	}
	q = applyPage(q, in.Limit, in.Offset)

	var servers []model.Server
	if err := q.Find(&servers).Error; err != nil {
		return nil, huma.Error500InternalServerError("list servers", err)
	}

	out := protocol.ListServersResponse{}
	for _, srv := range servers {
		info := protocol.ServerInfo{
			ID:        srv.ID,
			Name:      srv.Name,
			CreatedAt: srv.CreatedAt.UTC().Format(time.RFC3339),
			UpdatedAt: srv.UpdatedAt.UTC().Format(time.RFC3339),
		}
		info.Maintenance = srv.Maintenance
		info.Ephemeral = srv.Ephemeral
		if conn, ok := s.hub.server(srv.ID); ok {
			info.Connected = true
			info.Endpoints = conn.endpointList()
			if !global {
				info.Endpoints = conn.endpointsFor(protocol.RoleClient)
			}
			info.Draining = conn.isDraining()
			info.AllowIngress = conn.allowsIngress()
			info.Public = info.AllowIngress
			info.Clients = len(s.hub.clientsAttachedTo(srv.ID))
		}
		if global {
			info.OwnerID = srv.OwnerID
			if conn, ok := s.hub.server(srv.ID); ok {
				info.PeerURL = conn.peer()
			}
		}
		out.Servers = append(out.Servers, info)
	}
	return &listServersOutput{Body: out}, nil
}

// --- deletes ---

type deleteInput struct {
	ID string `path:"id" doc:"Resource id"`
}

type deleteOutput struct {
	Status int
}

// authorizeMutation checks that the caller may modify the resource. Global-reach
// callers may modify anything; everyone else must own it. An ownership backend
// error denies the request.
//
// It reports 404 rather than 403 for a resource the caller does not own, matching
// the read endpoints: whether an id exists is itself information.
func (s *Server) authorizeMutation(ctx context.Context, p auth.Principal, kind ownership.Kind, id string) error {
	if s.hasGlobalReach(ctx, p) {
		return nil
	}
	if p.OwnerID == "" {
		return huma.Error403Forbidden("select an owner scope before modifying resources")
	}
	owned, err := s.own.IsOwnedBy(ctx, p.OwnerID, kind, id)
	if err != nil || !owned {
		return huma.Error404NotFound("not found")
	}
	return nil
}

// checkCreateLimit refuses creating one more resource of kind for ownerID when the
// ownership store bounds that count and the owner is at it.
//
// It runs BEFORE anything is written, so a refusal leaves no row behind. An admin
// bypasses it, as does an empty owner (nothing is attributed, so nothing counts),
// and a store with no Limiter has no limit at all. Any failure to obtain an answer
// refuses the creation: an unknown count must not become an unlimited one.
func (s *Server) checkCreateLimit(ctx context.Context, p auth.Principal, ownerID string, kind ownership.Kind) error {
	if s.hasGlobalReach(ctx, p) || ownerID == "" {
		return nil
	}
	limiter, ok := s.own.(ownership.Limiter)
	if !ok {
		return nil
	}
	if err := limiter.CheckLimit(ctx, ownerID, kind); err != nil {
		if errors.Is(err, ownership.ErrLimitExceeded) {
			return huma.Error409Conflict(err.Error())
		}
		return huma.Error503ServiceUnavailable("resource limit backend unavailable", err)
	}
	return nil
}

func (s *Server) handleDeleteClient(ctx context.Context, in *deleteInput) (*deleteOutput, error) {
	p := principalFromContext(ctx)
	if err := s.authorizeMutation(ctx, p, ownership.KindClient, in.ID); err != nil {
		return nil, err
	}

	// Collect the tunnel ids before deleting so their ownership records can be
	// withdrawn from the store afterwards.
	var tunnelIDs []string
	if err := s.db.WithContext(ctx).Model(&model.Tunnel{}).
		Where("client_id = ?", in.ID).Pluck("id", &tunnelIDs).Error; err != nil {
		return nil, huma.Error500InternalServerError("list client tunnels", err)
	}

	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("client_id = ?", in.ID).Delete(&model.Tunnel{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", in.ID).Delete(&model.Client{}).Error
	}); err != nil {
		return nil, huma.Error500InternalServerError("delete client", err)
	}

	s.unregisterDeleted(ctx, ownership.KindTunnel, tunnelIDs...)
	s.unregisterDeleted(ctx, ownership.KindClient, in.ID)

	// Drop the agent's RPC socket so it cannot keep operating on a deleted
	// identity; it will fail re-authorization if it reconnects.
	if conn, ok := s.hub.client(in.ID); ok {
		conn.disconnect()
	}
	return &deleteOutput{Status: http.StatusNoContent}, nil
}

// handleDeleteServer deletes a server. It requires ADMIN, like registering one: a
// server carries every owner's relayed tunnels, so whoever could remove it could cut
// off all of them. Owning the server does not count -- an owner only ever came from
// the scope an admin happened to register it under.
func (s *Server) handleDeleteServer(ctx context.Context, in *deleteInput) (*deleteOutput, error) {
	p := principalFromContext(ctx)
	if !p.Admin {
		return nil, huma.Error403Forbidden("deleting a server requires an admin credential")
	}
	if err := s.db.WithContext(ctx).Where("id = ?", in.ID).Delete(&model.Server{}).Error; err != nil {
		return nil, huma.Error500InternalServerError("delete server", err)
	}
	s.unregisterDeleted(ctx, ownership.KindServer, in.ID)
	if conn, ok := s.hub.server(in.ID); ok {
		conn.disconnect()
	}
	return &deleteOutput{Status: http.StatusNoContent}, nil
}

type setServerMaintenanceInput struct {
	ID   string `path:"id" doc:"Server id"`
	Body protocol.SetServerMaintenanceRequest
}

type setServerMaintenanceOutput struct {
	Body protocol.ServerMaintenanceResponse
}

func (s *Server) handleSetServerMaintenance(ctx context.Context, in *setServerMaintenanceInput) (*setServerMaintenanceOutput, error) {
	if !principalFromContext(ctx).Admin {
		return nil, huma.Error403Forbidden("server maintenance requires an admin credential")
	}
	result := s.db.WithContext(ctx).Model(&model.Server{}).Where("id = ?", in.ID).
		Update("maintenance", in.Body.Maintenance)
	if result.Error != nil {
		return nil, huma.Error500InternalServerError("persist server maintenance", result.Error)
	}
	if result.RowsAffected == 0 {
		var count int64
		if err := s.db.WithContext(ctx).Model(&model.Server{}).Where("id = ?", in.ID).Count(&count).Error; err != nil {
			return nil, huma.Error500InternalServerError("load server", err)
		}
		if count == 0 {
			return nil, huma.Error404NotFound("no such server")
		}
	}

	out := protocol.ServerMaintenanceResponse{ServerID: in.ID, Maintenance: in.Body.Maintenance}
	if conn, ok := s.hub.server(in.ID); ok {
		conn.setMaintenance(in.Body.Maintenance)
	}
	if in.Body.Maintenance {
		out.EvictedClients = s.evictClientsAttachedTo(in.ID)
	}
	return &setServerMaintenanceOutput{Body: out}, nil
}

func (s *Server) handleDeleteTunnel(ctx context.Context, in *deleteInput) (*deleteOutput, error) {
	p := principalFromContext(ctx)
	if err := s.authorizeMutation(ctx, p, ownership.KindTunnel, in.ID); err != nil {
		return nil, err
	}
	var tunnel model.Tunnel
	if err := s.db.WithContext(ctx).Select("id", "client_id").Where("id = ?", in.ID).First(&tunnel).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, huma.Error500InternalServerError("load tunnel", err)
	}
	if err := s.db.WithContext(ctx).Where("id = ?", in.ID).Delete(&model.Tunnel{}).Error; err != nil {
		return nil, huma.Error500InternalServerError("delete tunnel", err)
	}
	s.unregisterDeleted(ctx, ownership.KindTunnel, in.ID)
	if tunnel.ClientID != "" {
		s.pushAssignment(ctx, tunnel.ClientID)
	}
	return &deleteOutput{Status: http.StatusNoContent}, nil
}

// unregisterDeleted withdraws the ownership records of resources whose rows were
// already deleted.
//
// It runs after the delete has committed, so a failure here must not fail the
// request: the resource is gone, and answering 500 tells the caller the delete did
// not happen when it did -- the console then shows an error for a delete that
// succeeded, and the tunnel delete skipped pushing the client its new assignment. A
// leftover record names a resource that no longer exists, which grants nothing, so
// it is logged for cleanup instead, as the reaper and sweeper already do.
func (s *Server) unregisterDeleted(ctx context.Context, kind ownership.Kind, ids ...string) {
	if len(ids) == 0 {
		return
	}
	if err := s.own.Unregister(ctx, kind, ids...); err != nil {
		log.Printf("tower: %s %v deleted, but withdrawing its ownership record failed: %v", kind, ids, err)
	}
}

// applyPage applies limit/offset when set.
func applyPage(q *gorm.DB, limit, offset int) *gorm.DB {
	if limit > 0 {
		q = q.Limit(limit)
	}
	if offset > 0 {
		q = q.Offset(offset)
	}
	return q
}
