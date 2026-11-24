package tower

// Tunnel management.
//
// The tower is the single source of truth for which tunnels exist. These endpoints are
// how one is defined and edited, and they are the ONLY writers: a client registering
// touches no tunnel row at all.
//
// So an operator in the console and someone running `mole tunnel add` are not two
// mechanisms: both call here, and the row they write is the one the serving client is
// then assigned. A client keeps no tunnel state of its own and proposes none, which is
// what leaves nothing to diverge.
//
// The Target lives on the management DTOs and never on the consumer-facing ones. A
// tunnel's target is the deployment's business, not its consumers'.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/PacketStream-LLC/mole/internal/id"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
)

// checkProxyProtocol refuses a PROXY protocol version the client cannot send.
func checkProxyProtocol(v protocol.ProxyProtocolVersion) error {
	switch v {
	case protocol.ProxyProtocolNone, protocol.ProxyProtocolV1, protocol.ProxyProtocolV2:
		return nil
	}
	return huma.Error400BadRequest("proxy_protocol must be \"v1\", \"v2\" or empty")
}

// resolveMode validates a requested tunnel mode and fills in the deployment's default
// for an empty one.
//
// Relayed is the default and the always-available path, so it is what an unspecified
// mode means -- unless this tower has the relayed path disabled, where a tunnel created
// in that mode would be defined and then refused at every broker. It defaults to direct
// and rejects an explicit "relayed" there instead, so the refusal lands on the request
// that asked for it rather than on a consumer later.
func (s *Server) resolveMode(requested protocol.TunnelMode) (protocol.TunnelMode, error) {
	if requested == "" {
		if s.cfg.DisableRelay {
			return protocol.ModeDirect, nil
		}
		return protocol.ModeRelayed, nil
	}
	if requested != protocol.ModeRelayed && requested != protocol.ModeDirect {
		return "", huma.Error400BadRequest("mode must be \"relayed\" or \"direct\"")
	}
	if requested == protocol.ModeRelayed && s.cfg.DisableRelay {
		return "", huma.Error409Conflict("the relayed path is administratively disabled " +
			"on this tower; define this tunnel as \"direct\", which negotiates peer-to-peer " +
			"and discloses each end's address to the other")
	}
	return requested, nil
}

// registerTunnelRoutes wires tunnel management onto the API.
func (s *Server) registerTunnelRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "create-tunnel",
		Method:      http.MethodPost,
		Path:        "/v1/tunnels",
		Summary:     "Define a tunnel on a client",
		Tags:        []string{"tunnels"},
	}, s.handleCreateTunnel)

	huma.Register(api, huma.Operation{
		OperationID: "update-tunnel",
		Method:      http.MethodPatch,
		Path:        "/v1/tunnels/{id}",
		Summary:     "Edit a tunnel's name, target or mode",
		Tags:        []string{"tunnels"},
	}, s.handleUpdateTunnel)

	huma.Register(api, huma.Operation{
		OperationID: "get-tunnel-config",
		Method:      http.MethodGet,
		Path:        "/v1/tunnels/{id}/config",
		Summary:     "Read a tunnel's configuration, including its target",
		Tags:        []string{"tunnels"},
	}, s.handleGetTunnelConfig)

	huma.Register(api, huma.Operation{
		OperationID: "check-tunnel-ownership",
		Method:      http.MethodGet,
		Path:        "/v1/tunnels/{id}/ownership",
		Summary:     "Check whether a tunnel belongs to an owner (admin only)",
		Tags:        []string{"tunnels"},
	}, s.handleCheckTunnelOwnership)
}

type checkTunnelOwnershipInput struct {
	ID      string `path:"id" doc:"Tunnel id"`
	OwnerID string `query:"owner_id" required:"true" doc:"Owner (project) to check the tunnel against"`
}

type checkTunnelOwnershipOutput struct {
	Body protocol.TunnelOwnership
}

func (s *Server) handleCheckTunnelOwnership(ctx context.Context, in *checkTunnelOwnershipInput) (*checkTunnelOwnershipOutput, error) {
	if !principalFromContext(ctx).Admin {
		return nil, huma.Error403Forbidden("checking tunnel ownership requires an admin credential")
	}
	ownerID := strings.TrimSpace(in.OwnerID)
	if ownerID == "" {
		return nil, huma.Error400BadRequest("owner_id is required")
	}

	var tun model.Tunnel
	if err := s.db.WithContext(ctx).Where("id = ?", in.ID).First(&tun).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, huma.Error404NotFound("tunnel not found")
		}
		return nil, huma.Error500InternalServerError("load tunnel", err)
	}

	owned, err := s.own.IsOwnedBy(ctx, ownerID, ownership.KindTunnel, tun.ID)
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("ownership backend unavailable", err)
	}
	return &checkTunnelOwnershipOutput{Body: protocol.TunnelOwnership{
		TunnelID: tun.ID,
		OwnerID:  ownerID,
		Owned:    owned,
		Name:     tun.Name,
		Mode:     tun.Mode,
	}}, nil
}

// --- read configuration ---
//
// Separate from GET /v1/tunnels/{id}, which answers with the CONSUMER's view and must
// never carry a target. Editing a tunnel means seeing where it points, so the caller
// who may modify it reads from here instead. Same row, different audience, and the
// authorization is what decides which one a caller gets.

type getTunnelConfigInput struct {
	ID string `path:"id" doc:"Tunnel id"`
}

type getTunnelConfigOutput struct {
	Body protocol.TunnelDetail
}

func (s *Server) handleGetTunnelConfig(ctx context.Context, in *getTunnelConfigInput) (*getTunnelConfigOutput, error) {
	p := principalFromContext(ctx)
	// The right to read a tunnel's target is the right to change it: both are
	// management of the same row, and neither belongs to a mere consumer.
	if err := s.authorizeMutation(ctx, p, ownership.KindTunnel, in.ID); err != nil {
		return nil, err
	}
	var tun model.Tunnel
	if err := s.db.WithContext(ctx).Where("id = ?", in.ID).First(&tun).Error; err != nil {
		return nil, huma.Error404NotFound("not found")
	}
	return &getTunnelConfigOutput{Body: tunnelDetail(tun)}, nil
}

// --- create ---

type createTunnelInput struct {
	Body protocol.CreateTunnelRequest
}

type createTunnelOutput struct {
	Status int
	Body   protocol.TunnelDetail
}

func (s *Server) handleCreateTunnel(ctx context.Context, in *createTunnelInput) (*createTunnelOutput, error) {
	p := principalFromContext(ctx)

	// A tunnel is owned through its client, so the right to define one on that client
	// is the right to modify the client itself. Reusing authorizeMutation keeps the
	// 404-not-403 convention: whether a client id exists is itself information.
	if err := s.authorizeMutation(ctx, p, ownership.KindClient, in.Body.ClientID); err != nil {
		return nil, err
	}

	var client model.Client
	if err := s.db.WithContext(ctx).Where("id = ?", in.Body.ClientID).First(&client).Error; err != nil {
		return nil, huma.Error404NotFound("not found")
	}
	if client.Ephemeral {
		return nil, huma.Error403Forbidden("ephemeral clients are consume-only and cannot export tunnels")
	}

	name := strings.TrimSpace(in.Body.Name)
	if name == "" {
		return nil, huma.Error400BadRequest("a tunnel needs a name")
	}
	if strings.TrimSpace(in.Body.Target) == "" {
		return nil, huma.Error400BadRequest("a tunnel needs a target: the client-local address it points at")
	}
	mode, err := s.resolveMode(in.Body.Mode)
	if err != nil {
		return nil, err
	}
	if err := checkProxyProtocol(in.Body.ProxyProtocol); err != nil {
		return nil, err
	}

	// The name identifies a tunnel within its client: it is what an operator refers to
	// one by, and what `mole tunnel remove <name>` resolves. Two tunnels sharing a name
	// on one client would make that reference ambiguous.
	var clash int64
	if err := s.db.WithContext(ctx).Model(&model.Tunnel{}).
		Where("client_id = ? AND name = ?", in.Body.ClientID, name).Count(&clash).Error; err != nil {
		return nil, huma.Error500InternalServerError("check tunnel name", err)
	}
	if clash > 0 {
		return nil, huma.Error409Conflict("this client already has a tunnel called " + name)
	}

	// The tunnel is attributed to the client's owner, so that owner's limit applies,
	// whoever is asking on its behalf.
	if err := s.checkCreateLimit(ctx, p, client.OwnerID, ownership.KindTunnel); err != nil {
		return nil, err
	}

	tun := model.Tunnel{
		ID:       id.NewTunnelID(),
		ClientID: in.Body.ClientID,
		Name:     name,
		Target:   in.Body.Target,
		Mode:     mode,

		ProxyProtocol: in.Body.ProxyProtocol,
	}
	if err := s.db.WithContext(ctx).Create(&tun).Error; err != nil {
		return nil, tunnelWriteError("create tunnel", name, err)
	}

	// Record ownership through the seam, with the client as parent -- the same shape
	// registration uses, so a vendor store sees one kind of tunnel, not two.
	if client.OwnerID != "" {
		clientRes := ownership.Resource{
			Kind: ownership.KindClient, ID: client.ID, OwnerID: client.OwnerID, Name: client.Name,
		}
		if err := s.own.Register(ctx, ownership.Resource{
			Kind:    ownership.KindTunnel,
			ID:      tun.ID,
			OwnerID: client.OwnerID,
			Parent:  &clientRes,
			Name:    tun.Name,
		}); err != nil {
			return nil, huma.Error500InternalServerError("record ownership", err)
		}
	}

	s.pushAssignment(ctx, tun.ClientID)

	return &createTunnelOutput{Status: http.StatusCreated, Body: tunnelDetail(tun)}, nil
}

func tunnelWriteError(action, name string, err error) error {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return huma.Error409Conflict("this client already has a tunnel called " + name)
	}
	return huma.Error500InternalServerError(action, err)
}

// --- update ---

type updateTunnelInput struct {
	ID   string `path:"id" doc:"Tunnel id"`
	Body protocol.UpdateTunnelRequest
}

type updateTunnelOutput struct {
	Body protocol.TunnelDetail
}

func (s *Server) handleUpdateTunnel(ctx context.Context, in *updateTunnelInput) (*updateTunnelOutput, error) {
	p := principalFromContext(ctx)
	if err := s.authorizeMutation(ctx, p, ownership.KindTunnel, in.ID); err != nil {
		return nil, err
	}

	var tun model.Tunnel
	if err := s.db.WithContext(ctx).Where("id = ?", in.ID).First(&tun).Error; err != nil {
		return nil, huma.Error404NotFound("not found")
	}

	updates := map[string]any{}
	if in.Body.Name != nil {
		name := strings.TrimSpace(*in.Body.Name)
		if name == "" {
			return nil, huma.Error400BadRequest("a tunnel needs a name")
		}
		if name != tun.Name {
			var clash int64
			if err := s.db.WithContext(ctx).Model(&model.Tunnel{}).
				Where("client_id = ? AND name = ? AND id <> ?", tun.ClientID, name, tun.ID).
				Count(&clash).Error; err != nil {
				return nil, huma.Error500InternalServerError("check tunnel name", err)
			}
			if clash > 0 {
				return nil, huma.Error409Conflict("this client already has a tunnel called " + name)
			}
		}
		updates["name"] = name
	}
	if in.Body.Target != nil {
		if strings.TrimSpace(*in.Body.Target) == "" {
			return nil, huma.Error400BadRequest("a tunnel needs a target")
		}
		updates["target"] = *in.Body.Target
	}
	if in.Body.Mode != nil {
		mode, err := s.resolveMode(*in.Body.Mode)
		if err != nil {
			return nil, err
		}
		updates["mode"] = mode
	}
	if in.Body.ProxyProtocol != nil {
		if err := checkProxyProtocol(*in.Body.ProxyProtocol); err != nil {
			return nil, err
		}
		updates["proxy_protocol"] = *in.Body.ProxyProtocol
	}
	if len(updates) == 0 {
		return &updateTunnelOutput{Body: tunnelDetail(tun)}, nil
	}

	if err := s.db.WithContext(ctx).Model(&model.Tunnel{}).Where("id = ?", tun.ID).
		Updates(updates).Error; err != nil {
		requested := tun.Name
		if in.Body.Name != nil {
			requested = strings.TrimSpace(*in.Body.Name)
		}
		return nil, tunnelWriteError("update tunnel", requested, err)
	}
	if err := s.db.WithContext(ctx).Where("id = ?", tun.ID).First(&tun).Error; err != nil {
		return nil, huma.Error500InternalServerError("reload tunnel", err)
	}

	s.pushAssignment(ctx, tun.ClientID)

	return &updateTunnelOutput{Body: tunnelDetail(tun)}, nil
}

// pushAssignment tells a connected client its tunnel assignment has changed, so an
// edit takes effect without waiting for the client to reconnect.
//
// It is best effort on purpose: a client that is offline will get the assignment when
// it next registers, which is the same source of truth. Failing the write because a
// client happened to be disconnected would make the tower's record depend on an
// agent's liveness.
func (s *Server) pushAssignment(ctx context.Context, clientID string) {
	conn, ok := s.hub.client(clientID)
	if !ok {
		return
	}
	assignment, err := s.assignmentFor(ctx, s.db, clientID)
	if err != nil {
		return
	}
	payload, err := json.Marshal(protocol.AssignmentPayload{Tunnels: assignment})
	if err != nil {
		return
	}
	_ = conn.send(protocol.Envelope{Type: protocol.MsgAssignment, Payload: payload})
}

// assignmentFor returns every tunnel the tower holds for a client, with targets: the
// client is the party that has to dial them.
func (s *Server) assignmentFor(ctx context.Context, db *gorm.DB, clientID string) ([]protocol.TunnelAssignment, error) {
	var tunnels []model.Tunnel
	if err := db.WithContext(ctx).Where("client_id = ?", clientID).Find(&tunnels).Error; err != nil {
		return nil, err
	}
	out := make([]protocol.TunnelAssignment, 0, len(tunnels))
	for _, t := range tunnels {
		out = append(out, protocol.TunnelAssignment{
			ID: t.ID, Name: t.Name, Target: t.Target, Mode: t.Mode, ProxyProtocol: t.ProxyProtocol,
		})
	}
	return out, nil
}

func tunnelDetail(t model.Tunnel) protocol.TunnelDetail {
	return protocol.TunnelDetail{
		ID: t.ID, Name: t.Name, ClientID: t.ClientID, Target: t.Target, Mode: t.Mode,
		ProxyProtocol: t.ProxyProtocol,
	}
}
