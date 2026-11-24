package tower

import (
	"context"
	"errors"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/danielgtaylor/huma/v2"
)

type choosingProvider struct {
	asked auth.Principal
	err   error
}

func (*choosingProvider) Name() string               { return "choosing" }
func (*choosingProvider) Resolver() auth.Resolver    { return nil }
func (*choosingProvider) Ownership() ownership.Store { return nil }
func (*choosingProvider) Methods() []auth.Method {
	return []auth.Method{{Kind: "oauth2", RequestInputs: []auth.RequestInput{
		{Header: "X-Project-Id", Name: "project", Label: "Project", Choices: true},
		{Header: "X-Region", Label: "Region"},
	}}}
}

func (p *choosingProvider) InputChoices(_ context.Context, principal auth.Principal, _ string) ([]auth.InputChoice, error) {
	p.asked = principal
	return []auth.InputChoice{{Value: "p-1", Label: "alpha"}}, p.err
}

// An input the provider can list is advertised with where to list it, and listing
// it answers for the caller.
func TestInputChoices(t *testing.T) {
	provider := &choosingProvider{}
	s := &Server{provider: provider}

	methods, err := s.handleAuthMethods(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	inputs := methods.Body.Methods[0].RequestInputs
	if inputs[0].ChoicesPath != "/v1/auth/inputs/X-Project-Id/choices" || inputs[0].Name != "project" {
		t.Fatalf("project input advertised as %+v", inputs[0])
	}
	if inputs[1].ChoicesPath != "" {
		t.Fatalf("an input without choices advertises %q", inputs[1].ChoicesPath)
	}

	ctx := context.WithValue(t.Context(), principalCtxKey{}, auth.Principal{UserID: "user-1"})
	out, err := s.handleInputChoices(ctx, &inputChoicesInput{Header: "x-project-id"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Choices) != 1 || out.Body.Choices[0].Value != "p-1" || out.Body.Choices[0].Label != "alpha" {
		t.Fatalf("choices = %+v", out.Body.Choices)
	}
	if provider.asked.UserID != "user-1" {
		t.Fatalf("provider was asked for %+v, want the caller", provider.asked)
	}

	var status huma.StatusError
	if _, err := s.handleInputChoices(ctx, &inputChoicesInput{Header: "X-Region"}); !errors.As(err, &status) || status.GetStatus() != 404 {
		t.Fatalf("an input without choices: err = %v, want 404", err)
	}
	provider.err = auth.ErrForbidden
	if _, err := s.handleInputChoices(ctx, &inputChoicesInput{Header: "X-Project-Id"}); !errors.As(err, &status) || status.GetStatus() != 403 {
		t.Fatalf("a forbidden listing: err = %v, want 403", err)
	}
}

// webProvider signs the web UI in with the mole-server client.
type webProvider struct{ choosingProvider }

func (*webProvider) Methods() []auth.Method {
	return []auth.Method{{Kind: "oauth2", Issuer: "https://issuer", ClientID: "mole-server",
		Scopes:        []string{"openid"},
		RequestInputs: []auth.RequestInput{{Header: "X-Project-Id", Name: "project", Label: "Project", Choices: true, EmptyLabel: "All accessible projects"}}}}
}

// A mole client signs in with the mole-client from client_auth, and the web UI never
// hears of it; without client_auth a mole client is not handed the mole-server client.
func TestClientAuthMethodsComeFromClientAuth(t *testing.T) {
	s := &Server{provider: &webProvider{}}
	s.cfg.ClientAuth.ClientID = "mole-client"

	web, err := s.handleAuthMethods(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := web.Body.Methods; len(got) != 1 || got[0].ClientID != "mole-server" {
		t.Fatalf("web methods = %+v, want only the mole-server client", got)
	}

	client, err := s.handleClientAuthMethods(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := client.Body.Methods
	if len(got) != 1 || got[0].ClientID != "mole-client" || got[0].Issuer != "https://issuer" {
		t.Fatalf("client methods = %+v, want the mole-client at the provider's issuer", got)
	}
	if len(got[0].RequestInputs) != 1 || got[0].RequestInputs[0].ChoicesPath == "" {
		t.Fatalf("mole clients are not asked for the project: %+v", got[0].RequestInputs)
	}
	// A mole client belongs to one project: it must pick one, with no empty answer.
	if in := got[0].RequestInputs[0]; !in.Required || in.EmptyLabel != "" {
		t.Fatalf("mole clients may leave the project empty: %+v", in)
	}
	if in := web.Body.Methods[0].RequestInputs[0]; in.Required {
		t.Fatalf("the web UI's project input became required: %+v", in)
	}
	if client.Body.TokenExchangePath != "" {
		t.Fatalf("client methods advertise the token exchange %q", client.Body.TokenExchangePath)
	}

	s.cfg.ClientAuth.ClientID = ""
	client, err = s.handleClientAuthMethods(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := client.Body.Methods; len(got) != 1 || got[0].Kind != "token" {
		t.Fatalf("client methods without client_auth = %+v, want token only", got)
	}
}
