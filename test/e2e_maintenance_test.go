package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

func apiPutJSONInto(t *testing.T, ctx context.Context, towerURL, token, path string, body, out any) int {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, towerURL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	return resp.StatusCode
}

func serverIDByName(t *testing.T, ctx context.Context, towerURL, token, name string) (protocol.ServerInfo, bool) {
	t.Helper()
	list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
	for _, s := range list.Servers {
		if s.Name == name {
			return s, true
		}
	}
	return protocol.ServerInfo{}, false
}

func TestAdminMaintenanceEvictsAttachedClientsToAnotherServer(t *testing.T) {
	const adminToken, tenantToken = "admin-token", "tenant-token"
	resolver := localResolver(t, map[string]auth.Principal{
		adminToken:  {OwnerID: "ops", UserID: "operator", Admin: true},
		tenantToken: {OwnerID: "ops", UserID: "tenant"},
	})
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{}, tower.WithResolver(resolver))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ports := map[string]string{}
	stateFiles := map[string]string{}
	stops := map[string]context.CancelFunc{}
	startServer := func(name string) {
		serverContext, stop := context.WithCancel(ctx)
		stops[name] = stop
		startServerAgentCfg(t, serverContext, config.ServerConfig{
			TowerURL:         towerURL,
			Token:            adminToken,
			Name:             name,
			StateFile:        stateFiles[name],
			WSListen:         ":" + ports[name],
			PublicIPOverride: "127.0.0.1",
			DisableWebRTC:    true,
		})
		waitForServerTransports(t, ctx, towerURL, adminToken, name, transport.NameWebSocket)
	}
	for _, name := range []string{"server-a", "server-b"} {
		ports[name] = freePortNumber(t)
		stateFiles[name] = filepath.Join(t.TempDir(), name+".state.json")
		startServer(name)
	}

	startExporter(t, ctx, towerURL, tenantToken, "maintained-exporter", echoAddr, molesdk.ModeRelayed)
	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     adminToken,
		StateFile: filepath.Join(t.TempDir(), "maintenance-consumer.state.json"),
	})
	defer consumer.Close()
	tunnelID := waitForTunnel(t, ctx, consumer, "echo")
	initial := dialTunnel(t, ctx, consumer, tunnelID)
	roundTrip(t, initial, []byte("before maintenance"))
	attachedPort := portOf(t, initial.RemoteAddr().String())
	_ = initial.Close()

	var maintained, remaining string
	for name, port := range ports {
		if port == attachedPort {
			maintained = name
		} else {
			remaining = name
		}
	}
	if maintained == "" {
		t.Fatalf("initial session used unexpected port %s", attachedPort)
	}
	target, _ := serverIDByName(t, ctx, towerURL, adminToken, maintained)
	path := "/v1/servers/" + target.ID + "/maintenance"
	on := protocol.SetServerMaintenanceRequest{Maintenance: true}

	if status := apiPutJSONInto(t, ctx, towerURL, tenantToken, path, on, nil); status != http.StatusForbidden {
		t.Fatalf("non-admin maintenance request returned %d, want 403", status)
	}
	if status := apiPutJSONInto(t, ctx, towerURL, adminToken, "/v1/servers/srv-missing/maintenance", on, nil); status != http.StatusNotFound {
		t.Fatalf("maintenance on an unknown server returned %d, want 404", status)
	}

	var resp protocol.ServerMaintenanceResponse
	if status := apiPutJSONInto(t, ctx, towerURL, adminToken, path, on, &resp); status != http.StatusOK {
		t.Fatalf("admin maintenance request returned %d", status)
	}
	if !resp.Maintenance || resp.EvictedClients != 1 {
		t.Fatalf("maintenance response = %+v, want maintenance with 1 evicted client", resp)
	}
	if listed, _ := serverIDByName(t, ctx, towerURL, adminToken, maintained); !listed.Maintenance || !listed.Connected {
		t.Fatalf("server list reports %+v, want connected and in maintenance", listed)
	}

	waitForTunnelOnPort(t, ctx, consumer, tunnelID, ports[remaining], "exporter to move off the server in maintenance")

	stops[maintained]()
	waitFor(t, func() bool {
		s, _ := serverIDByName(t, ctx, towerURL, adminToken, maintained)
		return !s.Connected
	}, maintained+" to disconnect")
	startServer(maintained)
	if listed, _ := serverIDByName(t, ctx, towerURL, adminToken, maintained); !listed.Maintenance {
		t.Fatal("maintenance did not survive the server reconnecting")
	}
	discovered, _ := apiGet[protocol.DiscoverServersResponse](t, ctx, towerURL, adminToken, "/v1/servers/discover")
	for _, s := range discovered.Servers {
		if s.ID == target.ID {
			t.Fatal("a server in maintenance became discoverable again after reconnecting")
		}
	}

	off := protocol.SetServerMaintenanceRequest{Maintenance: false}
	if status := apiPutJSONInto(t, ctx, towerURL, adminToken, path, off, &resp); status != http.StatusOK || resp.Maintenance {
		t.Fatalf("leaving maintenance returned %d, %+v", status, resp)
	}
	waitFor(t, func() bool {
		discovered, _ := apiGet[protocol.DiscoverServersResponse](t, ctx, towerURL, adminToken, "/v1/servers/discover")
		for _, s := range discovered.Servers {
			if s.ID == target.ID {
				return true
			}
		}
		return false
	}, maintained+" to be discoverable after maintenance ends")
}

func waitForTunnelOnPort(t *testing.T, ctx context.Context, consumer *molesdk.Client, tunnelID, port, what string) {
	t.Helper()
	waitFor(t, func() bool {
		attemptContext, stopAttempt := context.WithTimeout(ctx, time.Second)
		defer stopAttempt()
		connection, err := consumer.Dial(attemptContext, tunnelID)
		if err != nil {
			return false
		}
		defer connection.Close()
		if portOf(t, connection.RemoteAddr().String()) != port {
			return false
		}
		message := []byte("after maintenance")
		if _, err := connection.Write(message); err != nil {
			return false
		}
		response := make([]byte, len(message))
		if _, err := io.ReadFull(connection, response); err != nil {
			return false
		}
		return string(response) == string(message)
	}, what)
}
