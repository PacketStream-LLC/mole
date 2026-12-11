package e2e

// Tunnel management. The tower is the only authority on which tunnels exist: it allocates
// stable tunnel ids, tunnels are defined on it with no client-side config, and
// registering a client writes no tunnel.

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// createTunnel defines a tunnel through the management API and returns it.
func createTunnel(t *testing.T, ctx context.Context, towerURL, token string, req protocol.CreateTunnelRequest) protocol.TunnelDetail {
	t.Helper()
	var out protocol.TunnelDetail
	status := apiPostJSONInto(t, ctx, towerURL, token, "/v1/tunnels", req, &out)
	if status != http.StatusCreated {
		t.Fatalf("create tunnel %s: status %d", req.Name, status)
	}
	return out
}

// A tunnel id must survive a client reconnect.
func TestTunnelIDsAreStableAcrossReconnect(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// The same persisted client id registers twice, which is what a restart looks like to
	// the tower.
	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: stateFile,
	}
	defined := provisionTunnel(t, ctx, cfg, auth.BearerAuthorizer(token), "echo", echoAddr, "")

	first := runClientOnce(t, ctx, cfg)
	second := runClientOnce(t, ctx, cfg)

	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("expected one tunnel each time, got %d then %d", len(first), len(second))
	}
	if first[0].ID != defined.ID || second[0].ID != defined.ID {
		t.Fatalf("tunnel id changed across reconnect: defined %s, then %s and %s",
			defined.ID, first[0].ID, second[0].ID)
	}
}

// A tunnel defined on the tower is served by the client, and reconnecting that client
// does not destroy it.
func TestTowerDefinedTunnelSurvivesReconnectAndCarriesBytes(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: stateFile,
	}
	if got := runClientOnce(t, ctx, cfg); len(got) != 0 {
		t.Fatalf("a client with no configured tunnels was assigned %d", len(got))
	}

	clientID := clientIDFromState(t, stateFile)

	defined := createTunnel(t, ctx, towerURL, token, protocol.CreateTunnelRequest{
		ClientID: clientID,
		Name:     "console-echo",
		Target:   echoAddr,
	})
	if defined.Target != echoAddr {
		t.Fatalf("target = %q, want %q", defined.Target, echoAddr)
	}

	// The client reconnects and must be assigned that tunnel, not wipe it.
	assigned := runClientOnce(t, ctx, cfg)
	if len(assigned) != 1 {
		t.Fatalf("a tower-defined tunnel did not survive the client reconnect: assigned %d", len(assigned))
	}
	if assigned[0].ID != defined.ID {
		t.Fatalf("assigned tunnel id = %s, want %s", assigned[0].ID, defined.ID)
	}
	if assigned[0].Target != echoAddr {
		t.Fatalf("the client was not told where the tunnel points: target = %q", assigned[0].Target)
	}

	startClientCfg(t, ctx, cfg)

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	t.Cleanup(func() { _ = consumer.Close() })

	tunnelID := waitForTunnel(t, ctx, consumer, "console-echo")
	conn := dialTunnel(t, ctx, consumer, tunnelID)
	defer conn.Close()
	roundTrip(t, conn, []byte("hello over a tower-defined tunnel"))
}

// The management read carries the target; the consumer-facing read must not.
func TestTunnelConfigCarriesTargetAndTunnelInfoDoesNot(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: stateFile,
	})
	clientID := clientIDFromState(t, stateFile)

	created := createTunnel(t, ctx, towerURL, token, protocol.CreateTunnelRequest{
		ClientID: clientID,
		Name:     "console-echo",
		Target:   echoAddr,
	})

	cfg, status := apiGet[protocol.TunnelDetail](t, ctx, towerURL, token,
		"/v1/tunnels/"+created.ID+"/config")
	if status != http.StatusOK {
		t.Fatalf("GET tunnel config: status %d", status)
	}
	if cfg.Target != echoAddr {
		t.Fatalf("config target = %q, want %q", cfg.Target, echoAddr)
	}

	// The raw body must not contain the address at all.
	raw, status := apiGetRaw(t, ctx, towerURL, token, "/v1/tunnels/"+created.ID)
	if status != http.StatusOK {
		t.Fatalf("GET tunnel: status %d", status)
	}
	if strings.Contains(raw, echoAddr) {
		t.Fatalf("the consumer-facing tunnel read disclosed the target: %s", raw)
	}
}

// Registering a client must not create, alter or remove a tunnel. The tower's tunnel set,
// targets included, is read through the API before and after registrations with no
// persisted id, with the issued one, and after a target edit.
func TestRegistrationCannotWriteTunnels(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	otherAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	cfg := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "exporter",
		StateFile: stateFile,
	}
	runClientOnce(t, ctx, cfg)
	clientID := clientIDFromState(t, stateFile)

	createTunnel(t, ctx, towerURL, token, protocol.CreateTunnelRequest{
		ClientID: clientID, Name: "echo", Target: echoAddr,
	})
	createTunnel(t, ctx, towerURL, token, protocol.CreateTunnelRequest{
		ClientID: clientID, Name: "console-only", Target: otherAddr, Mode: protocol.ModeDirect,
	})
	before := tunnelSetFromAPI(t, ctx, towerURL, token)
	if len(before) != 2 {
		t.Fatalf("the tower holds %d tunnels before registering, want the 2 just defined", len(before))
	}

	// Re-attaching with the persisted id, as a restart does.
	runClientOnce(t, ctx, cfg)
	assertTunnelSetUnchanged(t, ctx, towerURL, token, before, "re-registering with a persisted id")

	// A new client registering.
	fresh := config.ClientConfig{
		TowerURL:  towerURL,
		Token:     token,
		Name:      "newcomer",
		StateFile: filepath.Join(t.TempDir(), "newcomer.state.json"),
	}
	if got := runClientOnce(t, ctx, fresh); len(got) != 0 {
		t.Fatalf("a newly registered client was assigned %d tunnels, want none", len(got))
	}
	assertTunnelSetUnchanged(t, ctx, towerURL, token, before, "registering a new client")

	// An operator edits a target and the client restarts. The edit must stand.
	edited := apiPatchJSON(t, ctx, towerURL, token, "/v1/tunnels/"+before["echo"].ID,
		protocol.UpdateTunnelRequest{Target: &otherAddr})
	if edited != http.StatusOK {
		t.Fatalf("edit the tunnel's target: status %d", edited)
	}
	afterEdit := tunnelSetFromAPI(t, ctx, towerURL, token)
	if afterEdit["echo"].Target != otherAddr {
		t.Fatalf("the edit did not land: target = %q", afterEdit["echo"].Target)
	}

	assigned := runClientOnce(t, ctx, cfg)
	assertTunnelSetUnchanged(t, ctx, towerURL, token, afterEdit,
		"re-registering after an operator edited a target")
	// The client is told the edited target.
	for _, a := range assigned {
		if a.Name == "echo" && a.Target != otherAddr {
			t.Fatalf("the client was assigned the stale target %q, want %q", a.Target, otherAddr)
		}
	}

	// The wire body is written by hand because the Go type has no tunnels field. The
	// tower may refuse it or ignore the extra key; the tunnel must not change.
	status := apiPostRawJSON(t, ctx, towerURL, token, "/v1/clients", `{
		"id": "`+clientID+`",
		"name": "exporter",
		"tunnels": [
			{"name": "echo", "target": "127.0.0.1:1", "mode": "relayed"},
			{"name": "smuggled", "target": "127.0.0.1:2", "mode": "relayed"}
		]
	}`)
	if status != http.StatusOK && status < 400 {
		t.Fatalf("a registration carrying tunnels returned %d; it must be honoured "+
			"without them or refused outright", status)
	}
	assertTunnelSetUnchanged(t, ctx, towerURL, token, afterEdit,
		"a registration that hand-crafted a tunnels field")
}

// tunnelSetFromAPI reads every tunnel the tower holds, keyed by name, with its target
// from the management read.
func tunnelSetFromAPI(t *testing.T, ctx context.Context, towerURL, token string) map[string]protocol.TunnelDetail {
	t.Helper()
	list, status := apiGet[protocol.ListTunnelsResponse](t, ctx, towerURL, token, "/v1/tunnels")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/tunnels: status %d", status)
	}
	out := make(map[string]protocol.TunnelDetail, len(list.Tunnels))
	for _, info := range list.Tunnels {
		detail, status := apiGet[protocol.TunnelDetail](t, ctx, towerURL, token,
			"/v1/tunnels/"+info.ID+"/config")
		if status != http.StatusOK {
			t.Fatalf("GET tunnel config %s: status %d", info.ID, status)
		}
		out[detail.Name] = detail
	}
	return out
}

// assertTunnelSetUnchanged fails if a tunnel was added or removed, or one's id, target or
// mode differs from want.
func assertTunnelSetUnchanged(t *testing.T, ctx context.Context, towerURL, token string, want map[string]protocol.TunnelDetail, after string) {
	t.Helper()
	got := tunnelSetFromAPI(t, ctx, towerURL, token)
	if len(got) != len(want) {
		t.Fatalf("%s changed the tunnel count: %d became %d", after, len(want), len(got))
	}
	for name, w := range want {
		g, ok := got[name]
		if !ok {
			t.Fatalf("%s removed the tunnel %q", after, name)
		}
		if g != w {
			t.Fatalf("%s altered the tunnel %q: %+v became %+v", after, name, w, g)
		}
	}
}

// A non-admin must not be able to define a tunnel on another owner's client.
func TestCreateTunnelRequiresOwningTheClient(t *testing.T) {
	t.Parallel()
	echoAddr := startEchoServer(t)
	resolver := localResolver(t, map[string]auth.Principal{
		"token-a":        {OwnerID: "owner-a", UserID: "user-a"},
		"token-b":        {OwnerID: "owner-b", UserID: "user-b"},
		serverAdminToken: serverAdmin(),
	})
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, serverAdminToken, "server")

	stateFile := filepath.Join(t.TempDir(), "a.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL:  towerURL,
		Token:     "token-a",
		Name:      "exporter-a",
		StateFile: stateFile,
	})
	clientA := clientIDFromState(t, stateFile)

	// 404, not 403: whether that client id exists is itself information.
	status := apiPostJSON(t, ctx, towerURL, "token-b", "/v1/tunnels",
		protocol.CreateTunnelRequest{ClientID: clientA, Name: "sneaky", Target: echoAddr})
	if status != http.StatusNotFound {
		t.Fatalf("cross-owner tunnel creation: status = %d, want 404", status)
	}
}

// direct_only belongs to a direct tunnel: a relayed one refuses it, and a tunnel moved
// to relayed loses it.
func TestDirectOnlyNeedsADirectTunnel(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL: towerURL, Token: token, Name: "exporter", StateFile: stateFile,
	})
	clientID := clientIDFromState(t, stateFile)

	var refused protocol.TunnelDetail
	if status := apiPostJSONInto(t, ctx, towerURL, token, "/v1/tunnels", protocol.CreateTunnelRequest{
		ClientID: clientID, Name: "relayed-strict", Target: "127.0.0.1:1", Mode: protocol.ModeRelayed, DirectOnly: true,
	}, &refused); status != http.StatusBadRequest {
		t.Fatalf("create a relayed tunnel with direct_only: status %d, want 400", status)
	}

	tun := createTunnel(t, ctx, towerURL, token, protocol.CreateTunnelRequest{
		ClientID: clientID, Name: "strict", Target: "127.0.0.1:1", Mode: protocol.ModeDirect, DirectOnly: true,
	})
	if !tun.DirectOnly {
		t.Fatal("the created tunnel did not keep direct_only")
	}
	path := "/v1/tunnels/" + tun.ID
	directOnly := func() bool {
		t.Helper()
		cfg, status := apiGet[protocol.TunnelDetail](t, ctx, towerURL, token, path+"/config")
		info, infoStatus := apiGet[protocol.TunnelInfo](t, ctx, towerURL, token, path)
		if status != http.StatusOK || infoStatus != http.StatusOK {
			t.Fatalf("read tunnel: status %d and %d", status, infoStatus)
		}
		if cfg.DirectOnly != info.DirectOnly {
			t.Fatalf("config says direct_only=%v, the consumer's view %v", cfg.DirectOnly, info.DirectOnly)
		}
		return cfg.DirectOnly
	}
	if !directOnly() {
		t.Fatal("direct_only was not stored")
	}

	relayed, on, off := protocol.ModeRelayed, true, false
	// Asking for both at once is a contradiction, not a request to clear it.
	if status := apiPatchJSON(t, ctx, towerURL, token, path,
		protocol.UpdateTunnelRequest{Mode: &relayed, DirectOnly: &on}); status != http.StatusBadRequest {
		t.Fatalf("relayed with direct_only: status %d, want 400", status)
	}
	if status := apiPatchJSON(t, ctx, towerURL, token, path,
		protocol.UpdateTunnelRequest{Mode: &relayed}); status != http.StatusOK || directOnly() {
		t.Fatalf("moving to relayed: status %d, direct_only still set: %v", status, directOnly())
	}
	if status := apiPatchJSON(t, ctx, towerURL, token, path,
		protocol.UpdateTunnelRequest{DirectOnly: &on}); status != http.StatusBadRequest {
		t.Fatalf("direct_only on a relayed tunnel: status %d, want 400", status)
	}
	direct := protocol.ModeDirect
	if status := apiPatchJSON(t, ctx, towerURL, token, path,
		protocol.UpdateTunnelRequest{Mode: &direct, DirectOnly: &on}); status != http.StatusOK || !directOnly() {
		t.Fatalf("direct with direct_only: status %d", status)
	}
	if status := apiPatchJSON(t, ctx, towerURL, token, path,
		protocol.UpdateTunnelRequest{DirectOnly: &off}); status != http.StatusOK || directOnly() {
		t.Fatalf("turning direct_only off: status %d", status)
	}
}
