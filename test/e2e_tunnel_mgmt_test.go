package e2e

// Tunnel management.
//
// The tower is the single source of truth for which tunnels exist. Three things follow,
// and all are tested here:
//
//   - A tunnel id is STABLE. The tower allocates it, so a client reconnecting leaves the
//     rows alone. An id that churned on every reconnect could not be a handle for
//     anything.
//   - A tunnel is defined on the TOWER and served by the client, with no local config
//     for it, and survives that client reconnecting.
//   - Registration WRITES NO TUNNEL. It is the one operation an agent performs
//     unprompted on every start, so it is where a second authority would appear.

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
//
// The tower allocates the id, so it is a handle a console, an export or an operator's
// bookmark can hold. Reconnecting is the event most likely to churn it, so that is what
// this replays.
func TestTunnelIDsAreStableAcrossReconnect(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// The same client identity registers twice, which is what a restart looks like to
	// the tower: a persisted client id replayed.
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

// A tunnel defined on the TOWER is served by the client, and reconnecting that client
// does not destroy it.
//
// This is the cloudflared-shaped case: an operator sets the target in the console, the
// client is assigned it and reverse-proxies to it. The client's own config never
// mentions it.
func TestTowerDefinedTunnelSurvivesReconnectAndCarriesBytes(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startServerAgent(t, ctx, towerURL, token, "server")

	// A client with nothing defined for it yet.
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

	// The operator defines the tunnel, including where it points.
	defined := createTunnel(t, ctx, towerURL, token, protocol.CreateTunnelRequest{
		ClientID: clientID,
		Name:     "console-echo",
		Target:   echoAddr,
	})
	if defined.Target != echoAddr {
		t.Fatalf("target = %q, want %q", defined.Target, echoAddr)
	}

	// The client reconnects and must be ASSIGNED that tunnel, not wipe it.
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

	// Now run the client for real and prove the bytes flow to the local target it was
	// only ever told about by the tower.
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
//
// Both describe the same row, and the difference is the audience: whoever manages a
// tunnel has to see where it points, and a consumer must never learn it. Keeping them as
// two endpoints is what makes that a property of the type rather than of remembering to
// clear a field.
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

	// The management read is what an edit form populates from.
	cfg, status := apiGet[protocol.TunnelDetail](t, ctx, towerURL, token,
		"/v1/tunnels/"+created.ID+"/config")
	if status != http.StatusOK {
		t.Fatalf("GET tunnel config: status %d", status)
	}
	if cfg.Target != echoAddr {
		t.Fatalf("config target = %q, want %q", cfg.Target, echoAddr)
	}

	// The consumer-facing read has nowhere to put a target, so the raw body must not
	// contain the address at all.
	raw, status := apiGetRaw(t, ctx, towerURL, token, "/v1/tunnels/"+created.ID)
	if status != http.StatusOK {
		t.Fatalf("GET tunnel: status %d", status)
	}
	if strings.Contains(raw, echoAddr) {
		t.Fatalf("the consumer-facing tunnel read disclosed the target: %s", raw)
	}
}

// Registering a client must not create, alter or remove a single tunnel.
//
// This is the invariant that makes the tower the only authority. Registration is the
// one write an agent performs unprompted, on every start, so it is exactly where a
// second authority reappears: a client that could report tunnels would overwrite a
// target an operator had just set in the console, silently, on its next restart.
//
// The assertion is against the API rather than the client's own view, because the
// question is what the TOWER holds. The tunnel set is read before and after, including
// each target, and a fresh registration is thrown at it in three shapes: with no
// persisted id, re-attaching to the issued one, and re-attaching after a target was
// edited underneath.
func TestRegistrationCannotWriteTunnels(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	otherAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A client with an identity, and two tunnels defined on it through the tower.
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

	// Re-attaching with the persisted id: the shape a restart takes.
	runClientOnce(t, ctx, cfg)
	assertTunnelSetUnchanged(t, ctx, towerURL, token, before, "re-registering with a persisted id")

	// A brand new client registering: nothing may appear for it either.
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

	// The case the removal exists for: an operator edits a target, and the client
	// restarts. The edit must stand.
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
	// And the client is told the edited target, so it serves what the console says.
	for _, a := range assigned {
		if a.Name == "echo" && a.Target != otherAddr {
			t.Fatalf("the client was assigned the stale target %q, want %q", a.Target, otherAddr)
		}
	}

	// Finally, a caller that TRIES. The wire body is written by hand, because the Go
	// type no longer has the field at all -- and a request being unrepresentable in
	// this repo's own client says nothing about what the tower does with one.
	//
	// Either answer is correct: refuse it, or ignore the extra key. What must not
	// happen is the tunnel changing.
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

// tunnelSetFromAPI reads every tunnel the tower holds, keyed by name, with its target.
//
// The target comes from the management read, because that is the field a registration
// used to overwrite -- a set of ids alone would pass while the addresses were being
// silently rewritten.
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

// assertTunnelSetUnchanged fails if the tower's tunnels differ from want in any way a
// registration could have caused: one added, one removed, or one's id, target or mode
// altered.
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

	// Owner B may not define a tunnel on owner A's client. 404, not 403: whether that
	// client id exists is itself information.
	status := apiPostJSON(t, ctx, towerURL, "token-b", "/v1/tunnels",
		protocol.CreateTunnelRequest{ClientID: clientA, Name: "sneaky", Target: echoAddr})
	if status != http.StatusNotFound {
		t.Fatalf("cross-owner tunnel creation: status = %d, want 404", status)
	}
}
