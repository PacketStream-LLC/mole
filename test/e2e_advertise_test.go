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

// TestServiceDiscoveryAdvertisesEveryTransport checks that an agent registers an endpoint
// per transport it opens, each address in its own transport's shape, and that the tower
// relays them as opaque strings.
func TestServiceDiscoveryAdvertisesEveryTransport(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A wildcard bind with an explicit public IP, as a server behind NAT uses. Each
	// transport needs its own published port.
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

	// WebRTC needs no port because it is reached by signaling.
	for _, name := range []string{transport.NameWebSocket, transport.NameTCP, transport.NameWebRTC} {
		if _, ok := byTransport[name]; !ok {
			t.Errorf("transport %q was enabled but not advertised; got %v", name, byTransport)
		}
	}

	// WebRTC's address is the agent's own id.
	if rtc := byTransport[transport.NameWebRTC]; strings.Contains(rtc, ":") {
		t.Errorf("webrtc address %q should be a signaling id, not an address", rtc)
	}

	ws := byTransport[transport.NameWebSocket]
	if ws == "" {
		t.Fatal("websocket was configured and must be advertised")
	}
	if want := "ws://127.0.0.1:" + wsPort + "/data"; ws != want {
		t.Errorf("websocket address = %q, want %q", ws, want)
	}

	// The raw TCP address is a bare host:port.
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

// A fixed port can belong to one transport only, so it goes to websocket and the others
// stay closed.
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

	// WebRTC is still present because it binds no port.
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
