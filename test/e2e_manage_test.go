package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// apiGet performs an authenticated GET against the tower and decodes the result.
func apiGet[T any](t *testing.T, ctx context.Context, towerURL, token, path string) (T, int) {
	t.Helper()
	var out T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, towerURL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode %s: %v (body=%s)", path, err, body)
		}
	}
	return out, resp.StatusCode
}

// apiGetRaw performs an authenticated GET and returns the response body verbatim.
//
// Decoding into a struct cannot prove a field is ABSENT -- an unknown field is silently
// dropped -- so a test asserting the API does not disclose something has to read the
// bytes it actually sent.
func apiGetRaw(t *testing.T, ctx context.Context, towerURL, token, path string) (string, int) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, towerURL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body), resp.StatusCode
}

// apiPostJSON performs an authenticated POST with a JSON body and returns the status.
func apiPostJSON(t *testing.T, ctx context.Context, towerURL, token, path string, body any) int {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, towerURL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// apiPostJSONInto is apiPostJSON for a call whose RESPONSE matters, decoding it into
// out. It exists because a minted token's value is returned once and nowhere else, so
// discarding the body would lose the credential.
func apiPostJSONInto(t *testing.T, ctx context.Context, towerURL, token, path string, body, out any) int {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, towerURL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode %s response: %v", path, err)
	}
	return resp.StatusCode
}

// apiPostRawJSON performs an authenticated POST with a body given as literal JSON.
//
// It exists for asserting what the tower does with a field its own DTOs cannot express.
// Marshalling a struct can only ever produce requests this repo already believes in, so
// a test about a REMOVED field has to write the bytes itself.
func apiPostRawJSON(t *testing.T, ctx context.Context, towerURL, token, path, body string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, towerURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// apiPatchJSON performs an authenticated PATCH with a JSON body and returns the status.
func apiPatchJSON(t *testing.T, ctx context.Context, towerURL, token, path string, body any) int {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, towerURL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH %s: %v", path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// apiDelete performs an authenticated DELETE and returns the status code.
func apiDelete(t *testing.T, ctx context.Context, towerURL, token, path string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, towerURL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// TestManagementEndpoints covers the admin API the UI is built on: listing is
// owner-scoped for ordinary callers and global for admins, deletes are
// authorized through the ownership store, and a cross-owner delete is reported as
// 404 rather than disclosing that the id exists.
func TestManagementEndpoints(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB, tokenReader, tokenAdmin = "owner-a-token", "owner-b-token", "reader-token", "admin-token"
	adminProfile := auth.Profile{
		DisplayName: "Tower Operator",
		Username:    "operator",
		Email:       "operator@example.com",
		PictureURL:  "https://example.com/operator.png",
	}
	resolver := localResolver(t, map[string]auth.Principal{
		tokenA:      {OwnerID: "owner-a", UserID: "a"},
		tokenB:      {OwnerID: "owner-b", UserID: "b"},
		tokenReader: {ReadOwnerIDs: []string{"owner-a", "owner-b"}, UserID: "reader"},
		tokenAdmin:  {OwnerID: "ops", UserID: "svc", Admin: true, Profile: adminProfile},
	})
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startExporter(t, ctx, towerURL, tokenA, "exporter-a", echoAddr, "")
	startExporter(t, ctx, towerURL, tokenB, "exporter-b", echoAddr, "")

	// Wait until both owners' clients have registered and connected.
	waitFor(t, func() bool {
		a, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenA, "/v1/clients")
		b, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenB, "/v1/clients")
		return len(a.Clients) == 1 && len(b.Clients) == 1 &&
			a.Clients[0].Connected && b.Clients[0].Connected
	}, "both clients to register and connect")

	// Each owner sees only its own client, and is not told the owner id (it
	// already knows its own, and disclosing it invites confusion).
	ownerA, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenA, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("owner A list clients: status %d", status)
	}
	if len(ownerA.Clients) != 1 {
		t.Fatalf("owner A sees %d clients, want 1", len(ownerA.Clients))
	}
	if ownerA.Clients[0].OwnerID != "" {
		t.Errorf("owner id disclosed to an owner-scoped caller: %q", ownerA.Clients[0].OwnerID)
	}
	if !ownerA.Clients[0].Connected {
		t.Error("registered client reported as not connected")
	}

	readable, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenReader, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("cross-project reader list clients: status %d", status)
	}
	if len(readable.Clients) != 2 {
		t.Fatalf("cross-project reader sees %d clients, want 2", len(readable.Clients))
	}
	readableTunnels, status := apiGet[protocol.ListTunnelsResponse](t, ctx, towerURL, tokenReader, "/v1/tunnels")
	if status != http.StatusOK {
		t.Fatalf("cross-project reader list tunnels: status %d", status)
	}
	if len(readableTunnels.Tunnels) != 2 {
		t.Fatalf("cross-project reader sees %d tunnels, want 2", len(readableTunnels.Tunnels))
	}
	if ownerA.Clients[0].TunnelCount != 1 {
		t.Errorf("tunnel count = %d, want 1", ownerA.Clients[0].TunnelCount)
	}

	// The admin sees every owner's clients, with owner ids attributed.
	all, status := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenAdmin, "/v1/clients")
	if status != http.StatusOK {
		t.Fatalf("admin list clients: status %d", status)
	}
	if len(all.Clients) < 2 {
		t.Fatalf("admin sees %d clients, want at least 2", len(all.Clients))
	}
	for _, c := range all.Clients {
		if c.OwnerID == "" {
			t.Errorf("client %s has no owner id in the admin view", c.ID)
		}
	}

	// /v1/info reports the deployment shape the UI adapts to.
	info, status := apiGet[protocol.TowerInfoResponse](t, ctx, towerURL, tokenAdmin, "/v1/info")
	if status != http.StatusOK {
		t.Fatalf("info: status %d", status)
	}
	if !info.Admin {
		t.Error("admin principal not reported as admin")
	}
	if len(info.AvailableProviders) == 0 {
		t.Error("no providers reported as compiled in")
	}
	wantProfile := protocol.PrincipalProfile{
		DisplayName: adminProfile.DisplayName,
		Username:    adminProfile.Username,
		Email:       adminProfile.Email,
		PictureURL:  adminProfile.PictureURL,
	}
	if info.Profile == nil || *info.Profile != wantProfile {
		t.Fatalf("profile = %+v, want %+v", info.Profile, wantProfile)
	}

	// A cross-owner delete must look identical to "not found".
	victim := ownerA.Clients[0].ID
	if got := apiDelete(t, ctx, towerURL, tokenReader, "/v1/clients/"+victim); got != http.StatusForbidden {
		t.Fatalf("ownerless cross-project delete returned %d, want 403", got)
	}
	if got := apiDelete(t, ctx, towerURL, tokenB, "/v1/clients/"+victim); got != http.StatusNotFound {
		t.Fatalf("cross-owner delete returned %d, want 404", got)
	}
	// ...and must not actually delete anything.
	stillThere, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenA, "/v1/clients")
	if len(stillThere.Clients) != 1 {
		t.Fatalf("cross-owner delete removed the client: %d remain", len(stillThere.Clients))
	}

	// The owner can delete its own client, which also removes its tunnels.
	if got := apiDelete(t, ctx, towerURL, tokenA, "/v1/clients/"+victim); got != http.StatusNoContent {
		t.Fatalf("owner delete returned %d, want 204", got)
	}
	gone, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, tokenA, "/v1/clients")
	for _, c := range gone.Clients {
		if c.ID == victim {
			t.Fatal("client still listed after delete")
		}
	}
	tunnels, _ := apiGet[protocol.ListTunnelsResponse](t, ctx, towerURL, tokenA, "/v1/tunnels")
	for _, tun := range tunnels.Tunnels {
		if tun.ClientID == victim {
			t.Fatalf("tunnel %s outlived its client", tun.ID)
		}
	}
}

// TestCORSWildcardRejected pins the startup guard: a credentialed API must not be
// configured with a wildcard origin, since that would let any site drive it as the
// signed-in user.
func TestCORSWildcardRejected(t *testing.T) {
	t.Parallel()
	_, err := tower.New(config.TowerConfig{
		Listen:      "127.0.0.1:0",
		Database:    t.TempDir() + "/cors.db",
		CORSOrigins: []string{"*"},
	})
	if err == nil {
		t.Fatal("tower.New accepted a wildcard CORS origin")
	}
}

func TestCORSPreflightAllowsEveryAPIMethod(t *testing.T) {
	t.Parallel()
	const origin = "http://ui.example"
	towerURL := startTower(t, config.TowerConfig{CORSOrigins: []string{origin}})
	ctx := context.Background()

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, err := http.NewRequestWithContext(ctx, http.MethodOptions, towerURL+"/v1/tunnels/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", method)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("preflight %s: %v", method, err)
		}
		_ = resp.Body.Close()
		if !strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), method) {
			t.Errorf("preflight for %s allowed %q", method, resp.Header.Get("Access-Control-Allow-Methods"))
		}
	}
}

// waitFor polls cond until it holds or the attempt budget is exhausted.
func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
