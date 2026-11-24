package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

func TestTowerEphemeralLeaseRenewalAndConsumeOnly(t *testing.T) {
	const token = "test-token"
	const lifetime = 2 * time.Second
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		Ephemeral:      config.Duration(lifetime),
	})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	registeredAt := time.Now()
	registered, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		Name:      "browser-consumer",
		Ephemeral: true,
	})
	if err != nil {
		t.Fatalf("register ephemeral client: %v", err)
	}
	if registered.Lease == nil {
		t.Fatal("ephemeral registration returned no lease")
	}
	firstExpiry := parseLeaseExpiry(t, *registered.Lease)
	if !firstExpiry.After(registeredAt) || firstExpiry.After(registeredAt.Add(lifetime+time.Second)) {
		t.Fatalf("lease expiry %s is outside the configured lifetime", firstExpiry)
	}
	if registered.Lease.RenewAfterSeconds <= 0 ||
		time.Duration(registered.Lease.RenewAfterSeconds)*time.Second >= lifetime {
		t.Fatalf("renew_after_seconds = %g, want a positive value below %s",
			registered.Lease.RenewAfterSeconds, lifetime)
	}

	listed, err := rest.ListClients(ctx, "browser-consumer")
	if err != nil || len(listed.Clients) != 1 {
		t.Fatalf("list ephemeral client: clients=%v err=%v", listed.Clients, err)
	}
	if !listed.Clients[0].Ephemeral || listed.Clients[0].ExpiresAt != registered.Lease.ExpiresAt {
		t.Fatalf("listed lease metadata = %+v, want ephemeral expiry %q",
			listed.Clients[0], registered.Lease.ExpiresAt)
	}

	_, err = rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		ID: registered.ID, Name: "not-fresh", Ephemeral: true,
	})
	assertStatus(t, err, http.StatusBadRequest)

	_, err = rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		ID: registered.ID, Name: "ordinary-conversion",
	})
	assertStatus(t, err, http.StatusConflict)

	_, err = rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: registered.ID, Name: "forbidden", Target: "127.0.0.1:1",
	})
	assertStatus(t, err, http.StatusForbidden)

	rpc, err := towerclient.DialRPC(ctx, towerURL, "client", registered.ID,
		auth.BearerAuthorizer(token), towerclient.HelloInfo{}, nil)
	if err != nil {
		t.Fatalf("dial ephemeral RPC: %v", err)
	}
	defer rpc.Close()

	attachCtx, cancelAttach := context.WithTimeout(ctx, time.Second)
	attachResponse, err := rpc.Request(attachCtx, protocol.MsgAttachRequest,
		protocol.AttachRequestPayload{ServerID: "server-does-not-matter"})
	cancelAttach()
	if err != nil {
		t.Fatalf("request forbidden attach: %v", err)
	}
	if attachResponse.Type != protocol.MsgError || attachResponse.ID == "" {
		t.Fatalf("attach response = %+v, want correlated error", attachResponse)
	}

	time.Sleep(200 * time.Millisecond)
	renewCtx, cancelRenew := context.WithTimeout(ctx, time.Second)
	renewedEnvelope, err := rpc.Request(renewCtx, protocol.MsgRenew, struct{}{})
	cancelRenew()
	if err != nil {
		t.Fatalf("renew ephemeral lease: %v", err)
	}
	if renewedEnvelope.Type != protocol.MsgRenewed {
		t.Fatalf("renew response type = %q, want %q", renewedEnvelope.Type, protocol.MsgRenewed)
	}
	var renewed protocol.RenewedPayload
	if err := json.Unmarshal(renewedEnvelope.Payload, &renewed); err != nil {
		t.Fatalf("decode renewed lease: %v", err)
	}
	if renewedExpiry := parseLeaseExpiry(t, renewed.Lease); !renewedExpiry.After(firstExpiry) {
		t.Fatalf("renewed expiry %s did not extend first expiry %s", renewedExpiry, firstExpiry)
	}
}

func TestTowerEphemeralRPCTicketIsOneTimeAndBound(t *testing.T) {
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		Ephemeral:      config.Duration(2 * time.Second),
	})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	ordinary, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: "ordinary"})
	if err != nil {
		t.Fatalf("register ordinary client: %v", err)
	}
	if ordinary.RPCTicket != "" {
		t.Fatal("ordinary registration returned an RPC ticket")
	}

	first := registerTicketClient(t, ctx, rest, "browser-one")
	second := registerTicketClient(t, ctx, rest, "browser-two")
	if first.RPCTicket == second.RPCTicket {
		t.Fatal("two ephemeral registrations returned the same RPC ticket")
	}

	rpc, err := towerclient.DialRPC(ctx, towerURL, "client", first.ID,
		rpcTicketAuthorizer(first.RPCTicket), towerclient.HelloInfo{}, nil)
	if err != nil {
		t.Fatalf("dial RPC with registration ticket: %v", err)
	}
	defer rpc.Close()
	pingCtx, cancelPing := context.WithTimeout(ctx, time.Second)
	if err := rpc.Ping(pingCtx); err != nil {
		t.Fatalf("ping ticket-authenticated RPC: %v", err)
	}
	cancelPing()

	if replay, replayErr := towerclient.DialRPC(ctx, towerURL, "client", first.ID,
		rpcTicketAuthorizer(first.RPCTicket), towerclient.HelloInfo{}, nil); replayErr == nil {
		_ = replay.Close()
		t.Fatal("one-time RPC ticket was accepted twice")
	}

	if mismatched, mismatchErr := towerclient.DialRPC(ctx, towerURL, "client", first.ID,
		rpcTicketAuthorizer(second.RPCTicket), towerclient.HelloInfo{}, nil); mismatchErr == nil {
		_ = mismatched.Close()
		t.Fatal("RPC ticket was accepted for a different client id")
	}
	if reused, reuseErr := towerclient.DialRPC(ctx, towerURL, "client", second.ID,
		rpcTicketAuthorizer(second.RPCTicket), towerclient.HelloInfo{}, nil); reuseErr == nil {
		_ = reused.Close()
		t.Fatal("mismatched RPC ticket remained usable after the failed attempt")
	}
}

func TestTowerEphemeralRPCTicketExpires(t *testing.T) {
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		Ephemeral:      config.Duration(2 * time.Second),
	}, tower.WithRPCTicketTTL(40*time.Millisecond))
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	registered := registerTicketClient(t, ctx, rest, "expiring-ticket")
	time.Sleep(80 * time.Millisecond)

	if rpc, err := towerclient.DialRPC(ctx, towerURL, "client", registered.ID,
		rpcTicketAuthorizer(registered.RPCTicket), towerclient.HelloInfo{}, nil); err == nil {
		_ = rpc.Close()
		t.Fatal("expired RPC ticket was accepted")
	}
}

func registerTicketClient(t *testing.T, ctx context.Context, rest *towerclient.REST, name string) protocol.RegisterClientResponse {
	t.Helper()
	registered, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{Name: name, Ephemeral: true})
	if err != nil {
		t.Fatalf("register ephemeral client %s: %v", name, err)
	}
	if registered.RPCTicket == "" {
		t.Fatalf("ephemeral registration %s returned no RPC ticket", name)
	}
	return registered
}

func rpcTicketAuthorizer(ticket string) auth.AuthorizeHook {
	return func(_ context.Context, request *http.Request) error {
		query := request.URL.Query()
		query.Set("ticket", ticket)
		request.URL.RawQuery = query.Encode()
		return nil
	}
}

func TestTowerEphemeralExpiryReapsAndDisconnects(t *testing.T) {
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		Ephemeral:      config.Duration(120 * time.Millisecond),
	})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	registered, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		Name: "short-lived", Ephemeral: true,
	})
	if err != nil {
		t.Fatalf("register ephemeral client: %v", err)
	}
	if registered.Lease == nil || registered.Lease.RenewAfterSeconds <= 0 ||
		time.Duration(registered.Lease.RenewAfterSeconds*float64(time.Second)) >= 120*time.Millisecond {
		t.Fatalf("sub-second lease has unsafe renewal schedule: %+v", registered.Lease)
	}
	rpc, err := towerclient.DialRPC(ctx, towerURL, "client", registered.ID,
		auth.BearerAuthorizer(token), towerclient.HelloInfo{}, nil)
	if err != nil {
		t.Fatalf("dial ephemeral RPC: %v", err)
	}
	defer rpc.Close()

	select {
	case <-rpc.Closed():
	case <-time.After(3 * time.Second):
		t.Fatal("expired ephemeral client's RPC remained connected")
	}
	waitFor(t, func() bool {
		listed, listErr := rest.ListClients(ctx, "short-lived")
		return listErr == nil && len(listed.Clients) == 0
	}, "expired ephemeral client to be reaped")

}

func TestTowerEphemeralZeroCreatesNonExpiringLease(t *testing.T) {
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token, Ephemeral: 0})
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	registered, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		Name: "operator-managed", Ephemeral: true,
	})
	if err != nil {
		t.Fatalf("register non-expiring ephemeral client: %v", err)
	}
	if registered.Lease == nil || registered.Lease.ExpiresAt != "" ||
		registered.Lease.RenewAfterSeconds != 0 {
		t.Fatalf("zero-duration lease = %+v, want no expiry or renewal timer", registered.Lease)
	}
	rpc, err := towerclient.DialRPC(ctx, towerURL, "client", registered.ID,
		auth.BearerAuthorizer(token), towerclient.HelloInfo{}, nil)
	if err != nil {
		t.Fatalf("dial non-expiring ephemeral RPC: %v", err)
	}
	defer rpc.Close()
	renewCtx, cancelRenew := context.WithTimeout(ctx, time.Second)
	renewedEnvelope, err := rpc.Request(renewCtx, protocol.MsgRenew, struct{}{})
	cancelRenew()
	if err != nil || renewedEnvelope.Type != protocol.MsgRenewed {
		t.Fatalf("renew non-expiring lease: envelope=%+v err=%v", renewedEnvelope, err)
	}
	time.Sleep(250 * time.Millisecond)
	listed, err := rest.ListClients(ctx, "operator-managed")
	if err != nil || len(listed.Clients) != 1 || listed.Clients[0].ExpiresAt != "" {
		t.Fatalf("non-expiring ephemeral client was reaped or gained expiry: clients=%v err=%v",
			listed.Clients, err)
	}
}

func TestTowerEphemeralReaperUnregistersExternalOwnership(t *testing.T) {
	const token = "tenant-token"
	resolver := localResolver(t, map[string]auth.Principal{
		token: {OwnerID: "tenant", UserID: "user"},
	})
	store := newExternalStore()
	towerURL := startTower(t, config.TowerConfig{
		Ephemeral: config.Duration(80 * time.Millisecond),
	}, tower.WithResolver(resolver), tower.WithOwnership(store))
	ctx := context.Background()
	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	registered, err := rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		Name: "external-owned", Ephemeral: true,
	})
	if err != nil {
		t.Fatalf("register externally owned ephemeral client: %v", err)
	}
	waitFor(t, func() bool {
		owned, ownershipErr := store.IsOwnedBy(ctx, "tenant", ownership.KindClient, registered.ID)
		return ownershipErr == nil && !owned
	}, "expired client ownership to be unregistered")
}

func parseLeaseExpiry(t *testing.T, lease protocol.Lease) time.Time {
	t.Helper()
	expiresAt, err := time.Parse(time.RFC3339Nano, lease.ExpiresAt)
	if err != nil {
		t.Fatalf("parse lease expiry %q: %v", lease.ExpiresAt, err)
	}
	if expiresAt.Location() != time.UTC && !strings.HasSuffix(lease.ExpiresAt, "Z") {
		t.Fatalf("lease expiry %q is not UTC", lease.ExpiresAt)
	}
	return expiresAt
}

func assertStatus(t *testing.T, err error, want int) {
	t.Helper()
	var statusErr *towerclient.StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != want {
		t.Fatalf("error = %v, want HTTP status %d", err, want)
	}
}
