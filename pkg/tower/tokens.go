package tower

// Agent token administration. A server cannot sign in, so it authenticates with a
// long-lived token minted here, one per server so each can be revoked alone. A token
// value is returned once, from the create call. The routes are always registered and
// answer 501 when the provider does not issue its own credentials.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerTokenRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-tokens",
		Method:      http.MethodGet,
		Path:        "/v1/tokens",
		Summary:     "List agent tokens (values are never returned)",
		Tags:        []string{"tokens"},
	}, s.handleListTokens)

	huma.Register(api, huma.Operation{
		OperationID: "create-token",
		Method:      http.MethodPost,
		Path:        "/v1/tokens",
		Summary:     "Mint an agent token and return it once",
		Tags:        []string{"tokens"},
	}, s.handleCreateToken)

	huma.Register(api, huma.Operation{
		OperationID: "revoke-token",
		Method:      http.MethodDelete,
		Path:        "/v1/tokens/{id}",
		Summary:     "Revoke an agent token",
		Tags:        []string{"tokens"},
	}, s.handleRevokeToken)
}

func (s *Server) tokenAdmin() (auth.TokenAdministrator, error) {
	ta, ok := s.provider.(auth.TokenAdministrator)
	if !ok {
		return nil, huma.Error501NotImplemented(
			"this tower does not issue its own agent tokens; credentials are managed by the identity provider")
	}
	return ta, nil
}

// requireTokenAdmin requires admin: an agent token is an instance-wide credential
// that authenticates with no person present. It answers 403, not 404, as account
// administration does.
func (s *Server) requireTokenAdmin(ctx context.Context) (auth.TokenAdministrator, error) {
	ta, err := s.tokenAdmin()
	if err != nil {
		return nil, err
	}
	if !principalFromContext(ctx).Admin {
		return nil, huma.Error403Forbidden("administering agent tokens requires admin")
	}
	return ta, nil
}

func tokenInfo(t auth.TokenInfo, self bool) protocol.TokenInfo {
	return protocol.TokenInfo{
		ID:        t.ID,
		OwnerID:   t.OwnerID,
		UserID:    t.UserID,
		Admin:     t.Admin,
		Label:     t.Label,
		CreatedAt: t.CreatedAt.UTC().Format(time.RFC3339),
		Self:      self,
	}
}

// --- list tokens ---

type listTokensOutput struct {
	Body protocol.ListTokensResponse
}

func (s *Server) handleListTokens(ctx context.Context, _ *struct{}) (*listTokensOutput, error) {
	ta, err := s.requireTokenAdmin(ctx)
	if err != nil {
		return nil, err
	}
	tokens, err := ta.ListTokens(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list tokens", err)
	}
	// The caller's own credential is marked so a UI can explain why it cannot be revoked
	// here.
	selfID, _ := ta.TokenIDForValue(ctx, tokenFromContext(ctx))

	out := &listTokensOutput{Body: protocol.ListTokensResponse{
		Tokens: make([]protocol.TokenInfo, 0, len(tokens)),
	}}
	for _, t := range tokens {
		out.Body.Tokens = append(out.Body.Tokens, tokenInfo(t, selfID != "" && t.ID == selfID))
	}
	return out, nil
}

// --- create token ---

type createTokenInput struct {
	Body protocol.CreateTokenRequest
}

type createTokenOutput struct {
	Status int
	Body   protocol.CreateTokenResponse
}

func (s *Server) handleCreateToken(ctx context.Context, in *createTokenInput) (*createTokenOutput, error) {
	ta, err := s.requireTokenAdmin(ctx)
	if err != nil {
		return nil, err
	}
	p := principalFromContext(ctx)

	// The owner defaults to the caller's. An explicit value wins, which is how an admin
	// provisions for another owner.
	ownerID := in.Body.OwnerID
	if ownerID == "" && !in.Body.Admin {
		ownerID = p.OwnerID
	}

	value, info, err := ta.CreateToken(ctx, ownerID, in.Body.UserID, in.Body.Label, in.Body.Admin)
	if err != nil {
		// The provider's message names the invariant that failed (an owner is required
		// unless admin).
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &createTokenOutput{
		Status: http.StatusCreated,
		Body: protocol.CreateTokenResponse{
			Token: tokenInfo(info, false),
			Value: value,
		},
	}, nil
}

// --- revoke token ---

type revokeTokenInput struct {
	ID string `path:"id" doc:"Token id"`
}

type revokeTokenOutput struct {
	Status int
}

func (s *Server) handleRevokeToken(ctx context.Context, in *revokeTokenInput) (*revokeTokenOutput, error) {
	ta, err := s.requireTokenAdmin(ctx)
	if err != nil {
		return nil, err
	}

	// Revoking the credential making this request would strand the caller mid-session
	// with no way to undo it.
	if selfID, ok := ta.TokenIDForValue(ctx, tokenFromContext(ctx)); ok && selfID == in.ID {
		return nil, huma.Error409Conflict("cannot revoke the token you are authenticating with")
	}

	if err := ta.RevokeToken(ctx, in.ID); err != nil {
		if errors.Is(err, local.ErrTokenNotFound) {
			return nil, huma.Error404NotFound("no such token")
		}
		return nil, huma.Error500InternalServerError("revoke token", err)
	}
	return &revokeTokenOutput{Status: http.StatusNoContent}, nil
}
