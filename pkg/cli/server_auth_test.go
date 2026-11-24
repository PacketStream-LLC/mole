package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
)

func TestServerOAuthAuthorizer(t *testing.T) {
	issuer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if err := request.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if request.Form.Get("grant_type") != "client_credentials" {
			t.Errorf("grant_type = %q", request.Form.Get("grant_type"))
		}
		if request.Form.Get("client_id") != "server-client" || request.Form.Get("client_secret") != "server-secret" {
			t.Errorf("client credentials = %q/%q", request.Form.Get("client_id"), request.Form.Get("client_secret"))
		}
		if request.Form.Get("audience") != "https://tower.example" {
			t.Errorf("audience = %q", request.Form.Get("audience"))
		}
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(map[string]any{
			"access_token": "server-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer issuer.Close()

	authorize, err := serverOAuthAuthorizer(config.ServerConfig{
		OAuthTokenURL:     issuer.URL,
		OAuthClientID:     "server-client",
		OAuthClientSecret: "server-secret",
		OAuthAudience:     "https://tower.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "https://tower.example/v1/info", nil)
	if err := authorize(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := request.Header.Get("Authorization"); got != "Bearer server-access-token" {
		t.Fatalf("Authorization = %q", got)
	}
}

func TestServerOAuthAuthorizerRejectsIncompleteConfiguration(t *testing.T) {
	_, err := serverOAuthAuthorizer(config.ServerConfig{OAuthClientID: "server-client"})
	if err == nil {
		t.Fatal("incomplete OAuth configuration was accepted")
	}
}
