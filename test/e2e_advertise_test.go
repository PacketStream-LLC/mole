package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// TestServiceDiscoveryAdvertisesEveryTransport pins what the tower is for: an agent
// opens whichever transports it can and REGISTERS an endpoint for each, so a
// consumer can be handed one it also supports.
//
// It also pins that each address is shaped by its own transport -- the websocket
// endpoint is a URL with a path, the raw TCP endpoint is a bare host:port -- and
// that the tower relays both without understanding either.
func TestServiceDiscoveryAdvertisesEveryTransport(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A wildcard bind with an explicit public IP: the shape a real server behind NAT
	// or in a container uses, since it cannot discover its own routable address.
	//
	// Each transport gets its OWN published port, because two cannot share one. That
	// is the honest model: a second reachable port cannot be invented behind NAT, so
	// exposing a second transport means the operator publishing a second port.
	wsPort := freePortNumber(t)
	tcpPort := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-discovery",
		StateFile:        filepath.Join(t.TempDir(), "server-discovery.state.json"),
		WSListen:         ":" + wsPort,
		TCPListen:        ":" + tcpPort,
		PublicIPOverride: "127.0.0.1",
	})

	var endpoints []protocol.Endpoint
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name == "server-discovery" && len(s.Endpoints) > 0 {
				endpoints = s.Endpoints
				return true
			}
		}
		return false
	}, "the server to register its tunnel endpoints")

	byTransport := map[string]string{}
	for _, ep := range endpoints {
		byTransport[ep.Transport] = ep.Address
	}

	// All three are advertised: the two address-based transports were each given a
	// port, and WebRTC needs none because it is reached by signaling.
	for _, name := range []string{transport.NameWebSocket, transport.NameTCP, transport.NameWebRTC} {
		if _, ok := byTransport[name]; !ok {
			t.Errorf("transport %q was enabled but not advertised; got %v", name, byTransport)
		}
	}

	// WebRTC's address is the agent's own id, not a host:port. Three transports, three
	// unrelated address shapes, one opaque field.
	if rtc := byTransport[transport.NameWebRTC]; strings.Contains(rtc, ":") {
		t.Errorf("webrtc address %q should be a signaling id, not an address", rtc)
	}

	// The websocket address carries the scheme and path only it needs.
	ws := byTransport[transport.NameWebSocket]
	if ws == "" {
		t.Fatal("websocket was configured and must be advertised")
	}
	if want := "ws://127.0.0.1:" + wsPort + "/data"; ws != want {
		t.Errorf("websocket address = %q, want %q", ws, want)
	}

	// The raw TCP address carries neither. Two transports, two address shapes, one
	// opaque field -- which is why a path cannot live in a shared type or in config.
	tcp := byTransport[transport.NameTCP]
	if tcp == "" {
		t.Fatal("tcp was configured with its own port and must be advertised")
	}
	if strings.Contains(tcp, "://") || strings.Contains(tcp, "/") {
		t.Errorf("tcp address %q must be a bare host:port", tcp)
	}
	if want := "127.0.0.1:" + tcpPort; tcp != want {
		t.Errorf("tcp address = %q, want %q", tcp, want)
	}
}

// A FIXED port can only belong to one transport, so it goes to websocket and the
// others stay closed. Binding it twice is impossible, and silently advertising a
// port that another transport actually owns would be worse than not offering it.
func TestFixedPortGoesToTheFallbackTransportOnly(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	port := freePortNumber(t)
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL:         towerURL,
		Token:            token,
		Name:             "server-fixed",
		StateFile:        filepath.Join(t.TempDir(), "server-fixed.state.json"),
		WSListen:         ":" + port,
		PublicIPOverride: "127.0.0.1",
	})

	var endpoints []protocol.Endpoint
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
		for _, s := range list.Servers {
			if s.Name == "server-fixed" && len(s.Endpoints) > 0 {
				endpoints = s.Endpoints
				return true
			}
		}
		return false
	}, "the server to register its tunnel endpoints")

	// The port went to websocket, and raw TCP got nothing: two listeners cannot
	// share one port. WebRTC is also present because it binds no port at all, so the
	// contention rule simply does not apply to it.
	byTransport := map[string]string{}
	for _, ep := range endpoints {
		byTransport[ep.Transport] = ep.Address
	}
	if _, ok := byTransport[transport.NameWebSocket]; !ok {
		t.Errorf("the fixed port should go to websocket; got %v", byTransport)
	}
	if _, ok := byTransport[transport.NameTCP]; ok {
		t.Errorf("tcp cannot share websocket's port, so it must not be advertised; got %v", byTransport)
	}
}
