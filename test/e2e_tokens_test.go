package e2e

// Agent token administration.
//
// A server is not a person and cannot sign in, so it authenticates with a long-lived
// token. Minting one per server is what makes a credential revocable on its own, and it
// is what lets a deployment stop reusing the seed token.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// A minted token authenticates, and its value is returned exactly once.
func TestMintedTokenWorksAndIsShownOnce(t *testing.T) {
	t.Parallel()
	const seed = "seed-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: seed})
	ctx := context.Background()

	value := createToken(t, ctx, towerURL, seed, "server-1")
	if !authenticates(t, towerURL, value) {
		t.Fatal("a freshly minted token does not authenticate")
	}

	// The listing must not carry credentials: read access to it would otherwise be the
	// ability to impersonate every agent.
	raw, status := apiGetRaw(t, ctx, towerURL, seed, "/v1/tokens")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/tokens: status %d", status)
	}
	if strings.Contains(raw, value) {
		t.Fatalf("the token listing disclosed a credential: %s", raw)
	}
}

// Revoking a token stops it working. That is the whole point of one token per agent.
func TestRevokedTokenStopsWorking(t *testing.T) {
	t.Parallel()
	const seed = "seed-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: seed})
	ctx := context.Background()

	value := createToken(t, ctx, towerURL, seed, "server-1")

	list, status := apiGet[protocol.ListTokensResponse](t, ctx, towerURL, seed, "/v1/tokens")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/tokens: status %d", status)
	}
	var id string
	for _, tok := range list.Tokens {
		if tok.Label == "server-1" {
			id = tok.ID
		}
	}
	if id == "" {
		t.Fatal("the minted token is not in the listing")
	}

	if got := apiDelete(t, ctx, towerURL, seed, "/v1/tokens/"+id); got != http.StatusNoContent {
		t.Fatalf("DELETE token: status %d, want 204", got)
	}
	if authenticates(t, towerURL, value) {
		t.Fatal("a revoked token still authenticates")
	}
}

// Revoking the credential making the request would succeed and then strand the caller,
// and unlike signing out there is no way to undo it. It is refused instead.
func TestCannotRevokeTheCallingToken(t *testing.T) {
	t.Parallel()
	const seed = "seed-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: seed})
	ctx := context.Background()

	// Mint one, then use IT to try to revoke itself.
	value := createToken(t, ctx, towerURL, seed, "self")
	list, _ := apiGet[protocol.ListTokensResponse](t, ctx, towerURL, value, "/v1/tokens")

	var selfID string
	for _, tok := range list.Tokens {
		if tok.Self {
			selfID = tok.ID
		}
	}
	if selfID == "" {
		t.Fatal("the listing does not mark the caller's own token, so a UI cannot explain why it is not revocable")
	}

	if got := apiDelete(t, ctx, towerURL, value, "/v1/tokens/"+selfID); got != http.StatusConflict {
		t.Fatalf("revoking the calling token: status %d, want 409", got)
	}
	// And it still works, because the refusal was not a partial success.
	if !authenticates(t, towerURL, value) {
		t.Fatal("a refused self-revocation still broke the credential")
	}
}

// Minting requires admin: an agent token authenticates with no person present, so a
// non-admin able to mint one could grant itself a durable credential.
func TestMintingRequiresAdmin(t *testing.T) {
	t.Parallel()
	const seed = "seed-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: seed})
	ctx := context.Background()

	// A non-admin token, minted by the admin seed credential.
	var out protocol.CreateTokenResponse
	if status := apiPostJSONInto(t, ctx, towerURL, seed, "/v1/tokens",
		protocol.CreateTokenRequest{Label: "tenant", OwnerID: "owner-a"}, &out); status != http.StatusCreated {
		t.Fatalf("mint non-admin token: status %d", status)
	}

	status := apiPostJSON(t, ctx, towerURL, out.Value, "/v1/tokens",
		protocol.CreateTokenRequest{Label: "escalation", Admin: true})
	if status != http.StatusForbidden {
		t.Fatalf("a non-admin minting a token: status %d, want 403", status)
	}
}
