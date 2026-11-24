package tower

// Agent token administration.
//
// A server is not a person and cannot sign in, so it authenticates with a long-lived
// token. These endpoints are what let an administrator mint one per server, which is
// what makes a credential revocable on its own: a server whose key leaks is revoked
// by deleting one row, without touching any other agent.
//
// Without them the only credential a server could use is the seed token, which is
// shared, administrative, and retired as soon as the instance has an admin. Minting
// per-agent tokens is therefore not a convenience -- it is what makes a provisioned
// deployment able to run servers at all.
//
// A token VALUE is returned exactly once, from the create call. Nothing recovers it
// afterwards, so a listing cannot be used to collect credentials.
//
// These exist only for a provider that ISSUES its own credentials. Like the account
// endpoints, they are always registered -- the OpenAPI document is built from a
// zero-value Server -- and report 501 when the active provider cannot administer
// tokens.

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

// registerTokenRoutes wires agent token administration onto the API.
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

// tokenAdmin returns the provider's token-administration capability, or a 501 when
// the active provider does not issue its own credentials.
func (s *Server) tokenAdmin() (auth.TokenAdministrator, error) {
	ta, ok := s.provider.(auth.TokenAdministrator)
	if !ok {
		return nil, huma.Error501NotImplemented(
			"this tower does not issue its own agent tokens; credentials are managed by the identity provider")
	}
	return ta, nil
}

// requireTokenAdmin authorizes token administration.
//
// An agent token is an instance-wide credential -- it can be minted with admin, and
// it authenticates without a person present -- so issuing one requires admin, not
// merely ownership of something. It returns 403 rather than 404 for the same reason
// account administration does: the endpoint itself is not a secret.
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
	// Mark the caller's own credential so a UI can explain why it cannot be revoked
	// here, rather than offering a control that would fail.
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

	// Default the owner to the caller's own. A non-admin token needs one, and the
	// caller's is the only sane default; an explicit value still wins, which is how an
	// admin provisions on another owner's behalf.
	ownerID := in.Body.OwnerID
	if ownerID == "" && !in.Body.Admin {
		ownerID = p.OwnerID
	}

	value, info, err := ta.CreateToken(ctx, ownerID, in.Body.UserID, in.Body.Label, in.Body.Admin)
	if err != nil {
		// The provider holds the invariants (an owner is required unless admin), and
		// its message names which one failed, so it is worth passing through.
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

	// Refuse to revoke the credential making this request. It would succeed and then
	// strand the caller mid-session, which is worse than a clear refusal -- and unlike
	// signing out, there is no way to undo it.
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
