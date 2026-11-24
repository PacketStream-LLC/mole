package tower

// Sign-in endpoints.
//
// These delegate entirely to the active provider. The tower knows that "some
// deployments exchange a password for a token" and "some redirect to an identity
// provider", but it implements neither: a provider that does not support passwords
// simply does not implement auth.PasswordAuthenticator, and the endpoint reports
// 501 rather than the tower growing a second, weaker credential path of its own.

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/danielgtaylor/huma/v2"
)

// registerAuthRoutes wires the credential endpoints onto the API. The sign-in and
// methods operations are in publicOperations, since they must work before a caller
// has any credentials.
func (s *Server) registerAuthRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "auth-methods",
		Method:      http.MethodGet,
		Path:        "/v1/auth/methods",
		Summary:     "Describe how to authenticate with this tower",
		Tags:        []string{"auth"},
	}, s.handleAuthMethods)

	// A mole client signs in apart from the web UI: with the mole-client, a public
	// client it drives itself, and never through the tower's code exchange.
	huma.Register(api, huma.Operation{
		OperationID: "client-auth-methods",
		Method:      http.MethodGet,
		Path:        "/v1/client-auth/methods",
		Summary:     "Describe how a mole client signs in to this tower",
		Tags:        []string{"auth"},
	}, s.handleClientAuthMethods)

	huma.Register(api, huma.Operation{
		OperationID: "auth-signin",
		Method:      http.MethodPost,
		Path:        "/v1/auth/signin",
		Summary:     "Exchange a username and password for a bearer token",
		Tags:        []string{"auth"},
	}, s.handleSignIn)

	huma.Register(api, huma.Operation{
		OperationID: "auth-signout",
		Method:      http.MethodPost,
		Path:        "/v1/auth/signout",
		Summary:     "Revoke the calling credential",
		Tags:        []string{"auth"},
	}, s.handleSignOut)

	// Listing an input's choices needs the caller's credential: what a caller may
	// pick (their projects, say) depends on who they are.
	if _, ok := s.provider.(auth.InputChooser); ok {
		huma.Register(api, huma.Operation{
			OperationID: "auth-input-choices",
			Method:      http.MethodGet,
			Path:        "/v1/auth/inputs/{header}/choices",
			Summary:     "List the values the caller may give a sign-in request input",
			Tags:        []string{"auth"},
		}, s.handleInputChoices)
	}

	// The token exchange endpoint exists only when the provider has a CONFIDENTIAL
	// client that actually needs server-side exchange. A public-client or token-only
	// deployment does not register it -- the browser runs PKCE itself -- so it is
	// absent from the API rather than answering 501.
	if ex, ok := s.provider.(auth.TokenExchanger); ok && ex.ExchangeConfigured() {
		huma.Register(api, huma.Operation{
			OperationID: "auth-token",
			Method:      http.MethodPost,
			Path:        "/v1/auth/token",
			Summary:     "Exchange an OAuth2 authorization code for a token",
			Tags:        []string{"auth"},
		}, s.handleTokenExchange)
	}
}

// --- methods ---

type authMethodsOutput struct {
	Body protocol.AuthMethodsResponse
}

func (s *Server) handleAuthMethods(_ context.Context, _ *struct{}) (*authMethodsOutput, error) {
	out := protocol.AuthMethodsResponse{Provider: s.activeProvider}

	// A confidential OAuth2 client cannot be driven from a browser directly, so
	// advertise the tower's exchange endpoint for the browser to post its code to.
	// A public client advertises nothing here and the browser exchanges its own code.
	if ex, ok := s.provider.(auth.TokenExchanger); ok && ex.ExchangeConfigured() {
		out.TokenExchangePath = "/v1/auth/token"
	}

	if d, ok := s.provider.(auth.MethodDescriber); ok {
		out.Methods = s.advertise(d.Methods())
	}
	if len(out.Methods) == 0 {
		// A provider that describes nothing still accepts pre-issued tokens, which
		// is how agents authenticate everywhere.
		out.Methods = []protocol.AuthMethod{{Kind: "token"}}
	}
	return &authMethodsOutput{Body: out}, nil
}

// handleClientAuthMethods tells a mole client how to sign in. It never advertises the
// token exchange: that is for a browser holding the tower's confidential client.
func (s *Server) handleClientAuthMethods(_ context.Context, _ *struct{}) (*authMethodsOutput, error) {
	out := protocol.AuthMethodsResponse{Provider: s.activeProvider}
	out.Methods = s.advertise(s.clientAuthMethods())
	if len(out.Methods) == 0 {
		out.Methods = []protocol.AuthMethod{{Kind: "token"}}
	}
	return &authMethodsOutput{Body: out}, nil
}

// clientAuthMethods is how a mole client signs in. OAuth2 is the mole-client from the
// tower's client_auth, never the web UI's client; without client_auth a mole client
// has no OAuth2 sign-in. Password sign-in is the same for every caller and is passed
// through. The request inputs (the headers every request carries, such as the
// project) are the provider's, whichever client signed in, but a mole client must
// give each one: it acts for exactly one owner, so it cannot be left empty to read
// across several the way the web UI's can.
func (s *Server) clientAuthMethods() []auth.Method {
	var web []auth.Method
	if d, ok := s.provider.(auth.MethodDescriber); ok {
		web = d.Methods()
	}
	ca := s.cfg.ClientAuth
	var out []auth.Method
	oauth2 := false
	for _, m := range web {
		if m.Kind != "oauth2" {
			m.RequestInputs = requiredInputs(m.RequestInputs)
			out = append(out, m)
			continue
		}
		if ca.ClientID == "" {
			continue
		}
		oauth2 = true
		scopes := ca.Scopes
		if len(scopes) == 0 {
			scopes = m.Scopes
		}
		out = append(out, auth.Method{
			Kind:          "oauth2",
			Issuer:        cmp.Or(ca.Issuer, m.Issuer),
			ClientID:      ca.ClientID,
			Scopes:        scopes,
			RequestInputs: requiredInputs(m.RequestInputs),
		})
	}
	// A provider that signs the web UI in some other way can still take OAuth2 tokens
	// from mole clients when client_auth names the issuer itself.
	if !oauth2 && ca.ClientID != "" && ca.Issuer != "" {
		out = append(out, auth.Method{Kind: "oauth2", Issuer: ca.Issuer, ClientID: ca.ClientID, Scopes: ca.Scopes})
	}
	return out
}

// requiredInputs makes each input one a mole client must give. The empty answer and
// the description written for the web UI, which explains leaving it empty, go.
func requiredInputs(inputs []auth.RequestInput) []auth.RequestInput {
	out := make([]auth.RequestInput, 0, len(inputs))
	for _, in := range inputs {
		in.Required = true
		in.EmptyLabel = ""
		in.Description = ""
		out = append(out, in)
	}
	return out
}

// advertise turns a provider's methods into what the methods endpoints return.
func (s *Server) advertise(methods []auth.Method) []protocol.AuthMethod {
	_, chooser := s.provider.(auth.InputChooser)
	var out []protocol.AuthMethod
	for _, m := range methods {
		method := protocol.AuthMethod{
			Kind:     m.Kind,
			Issuer:   m.Issuer,
			ClientID: m.ClientID,
			Scopes:   m.Scopes,
		}
		for _, input := range m.RequestInputs {
			advertised := protocol.AuthRequestInput{
				Header:      input.Header,
				Name:        input.Name,
				Label:       input.Label,
				Placeholder: input.Placeholder,
				Description: input.Description,
				EmptyLabel:  input.EmptyLabel,
				Required:    input.Required,
			}
			if input.Choices && chooser {
				advertised.ChoicesPath = inputChoicesPath(input.Header)
			}
			method.RequestInputs = append(method.RequestInputs, advertised)
		}
		out = append(out, method)
	}
	return out
}

// --- input choices ---

func inputChoicesPath(header string) string {
	return "/v1/auth/inputs/" + url.PathEscape(header) + "/choices"
}

type inputChoicesInput struct {
	Header string `path:"header" doc:"The request input's header, as advertised in /v1/auth/methods"`
}

type inputChoicesOutput struct {
	Body protocol.AuthInputChoicesResponse
}

// handleInputChoices lists the values the caller may give one of the request inputs
// the provider advertises, so a sign-in can offer a selection.
func (s *Server) handleInputChoices(ctx context.Context, in *inputChoicesInput) (*inputChoicesOutput, error) {
	chooser, ok := s.provider.(auth.InputChooser)
	if !ok || !s.advertisesChoices(in.Header) {
		return nil, huma.Error404NotFound("this tower lists no choices for " + in.Header)
	}
	choices, err := chooser.InputChoices(ctx, principalFromContext(ctx), in.Header)
	switch {
	case errors.Is(err, auth.ErrForbidden):
		return nil, huma.Error403Forbidden("forbidden")
	case errors.Is(err, auth.ErrUnauthenticated):
		return nil, huma.Error401Unauthorized("unauthenticated")
	case err != nil:
		log.Printf("tower: list choices for %s: %v", in.Header, err)
		return nil, huma.Error502BadGateway("could not list the choices")
	}
	out := protocol.AuthInputChoicesResponse{Choices: make([]protocol.AuthInputChoice, 0, len(choices))}
	for _, c := range choices {
		out.Choices = append(out.Choices, protocol.AuthInputChoice{Value: c.Value, Label: c.Label})
	}
	return &inputChoicesOutput{Body: out}, nil
}

// advertisesChoices reports whether the provider advertises an input with choices
// under header.
func (s *Server) advertisesChoices(header string) bool {
	d, ok := s.provider.(auth.MethodDescriber)
	if !ok {
		return false
	}
	for _, m := range d.Methods() {
		for _, input := range m.RequestInputs {
			if input.Choices && strings.EqualFold(input.Header, header) {
				return true
			}
		}
	}
	return false
}

// --- sign in ---

type signInInput struct {
	Body protocol.SignInRequest
}

type signInOutput struct {
	Body protocol.SignInResponse
}

func (s *Server) handleSignIn(ctx context.Context, in *signInInput) (*signInOutput, error) {
	pa, ok := s.provider.(auth.PasswordAuthenticator)
	if !ok {
		return nil, huma.Error501NotImplemented("this tower does not accept password sign-in; see /v1/auth/methods")
	}

	token, expiresIn, err := pa.SignInPassword(ctx, in.Body.Username, in.Body.Password)
	if err != nil {
		// Every credential failure is reported identically so the response cannot
		// be used to tell a wrong password from an unknown username.
		return nil, huma.Error401Unauthorized("invalid username or password")
	}
	return &signInOutput{Body: protocol.SignInResponse{
		Token:     token,
		ExpiresIn: expiresIn,
	}}, nil
}

// --- token exchange ---

type tokenExchangeInput struct {
	Body protocol.TokenExchangeRequest
}

type tokenExchangeOutput struct {
	Body protocol.TokenExchangeResponse
}

// handleTokenExchange completes an OAuth2 authorization-code exchange server-side
// and returns the token to the caller. This is the confidential-client path: a
// browser cannot hold the client secret, so it posts its code here and the tower,
// which does hold the secret, performs the exchange. The tower keeps nothing; the
// token is handed back for the caller to use as a bearer.
func (s *Server) handleTokenExchange(ctx context.Context, in *tokenExchangeInput) (*tokenExchangeOutput, error) {
	ex, ok := s.provider.(auth.TokenExchanger)
	if !ok {
		return nil, huma.Error501NotImplemented("this tower does not exchange authorization codes; see /v1/auth/methods")
	}
	if in.Body.Code == "" || in.Body.RedirectURI == "" {
		return nil, huma.Error400BadRequest("code and redirect_uri are required")
	}

	tok, err := ex.ExchangeCode(ctx, auth.TokenExchange{
		Code:        in.Body.Code,
		RedirectURI: in.Body.RedirectURI,
		Verifier:    in.Body.Verifier,
	})
	if err != nil {
		log.Printf("tower: %s authorization code exchange failed: %v", s.activeProvider, err)
		// The issuer rejected the code (spent, wrong redirect, bad verifier). The
		// specific reason is not surfaced to the caller.
		return nil, huma.Error401Unauthorized("authorization code exchange failed")
	}
	return &tokenExchangeOutput{Body: protocol.TokenExchangeResponse{
		Token:        tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresIn:    tok.ExpiresIn,
	}}, nil
}

// --- sign out ---

type signOutOutput struct {
	Status int
}

func (s *Server) handleSignOut(ctx context.Context, _ *struct{}) (*signOutOutput, error) {
	pa, ok := s.provider.(auth.PasswordAuthenticator)
	if !ok {
		return &signOutOutput{Status: http.StatusNoContent}, nil
	}

	// The credential to revoke is the one that authenticated this request. Taking it
	// from the request rather than the body means a caller can only ever sign
	// themselves out.
	token := tokenFromContext(ctx)
	if token == "" {
		return &signOutOutput{Status: http.StatusNoContent}, nil
	}
	if err := pa.SignOut(ctx, token); err != nil && !errors.Is(err, context.Canceled) {
		return nil, huma.Error500InternalServerError("revoke credential", err)
	}
	return &signOutOutput{Status: http.StatusNoContent}, nil
}
