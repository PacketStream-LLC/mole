package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/server"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// A rolling restart of ephemeral servers that share ONE public URL behind a load
// balancer, as a Kubernetes Deployment runs them: clients move off the server that
// stops, spread back onto the one that returns, the tunnels keep working throughout,
// and the stopped server's identity does not linger in the fleet.
//
// The balancer is round-robin and knows nothing about mole, so most connections land
// on a server other than the one their address names and are forwarded.
func TestRollingRestartRebalancesEphemeralServers(t *testing.T) {
	const token = "test-token"
	const exporters = 6
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{
		BootstrapToken: token,
		Rebalance:      config.Duration(300 * time.Millisecond),
		ServerGrace:    config.Duration(time.Minute),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lb := startLoadBalancer(t)

	type running struct {
		cancel context.CancelFunc
		done   chan struct{}
	}
	start := func(name string) running {
		serverContext, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		port := freePortNumber(t)
		lb.add(port)
		go func() {
			defer close(done)
			defer lb.remove(port)
			_ = server.New(config.ServerConfig{
				TowerURL:       towerURL,
				Token:          token,
				Name:           name,
				Ephemeral:      true,
				WSListen:       "127.0.0.1:" + port,
				WSAdvertiseURL: lb.url,
				PeerURL:        "ws://127.0.0.1:" + port + "/data",
				DisableWebRTC:  true,
				DrainTimeout:   config.Duration(5 * time.Second),
			}).Run(serverContext)
		}()
		waitFor(t, func() bool { return len(connectedServers(t, ctx, towerURL, token, name)) == 1 },
			"server "+name+" to connect")
		return running{cancel: stop, done: done}
	}

	first := start("kubernetes-01")
	defer func() { first.cancel(); <-first.done }()

	for i := range exporters {
		name := fmt.Sprintf("exporter-%d", i)
		cfg := config.ClientConfig{
			TowerURL:      towerURL,
			Token:         token,
			Name:          name,
			StateFile:     filepath.Join(t.TempDir(), name+".state.json"),
			DisableWebRTC: true,
		}
		provisionTunnel(t, ctx, cfg, auth.BearerAuthorizer(token), "echo-"+name, echoAddr, molesdk.ModeRelayed)
		startClientCfg(t, ctx, cfg)
	}
	waitFor(t, func() bool { return attachedTotal(attachments(t, ctx, towerURL, token)) == exporters },
		"every exporter to attach")

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()
	tunnelIDs := make([]string, exporters)
	for i := range exporters {
		tunnelIDs[i] = waitForTunnel(t, ctx, consumer, fmt.Sprintf("echo-exporter-%d", i))
	}
	everyTunnelWorks := func(what string) {
		t.Helper()
		for _, id := range tunnelIDs {
			conn := dialTunnel(t, ctx, consumer, id)
			roundTrip(t, conn, []byte(what))
			_ = conn.Close()
		}
	}
	everyTunnelWorks("one server")

	// A second server joins: after its warm-up the tower moves half the clients onto it.
	second := start("kubernetes-02")
	defer func() { second.cancel(); <-second.done }()
	waitForBalance(t, ctx, towerURL, token, 3, 3)
	everyTunnelWorks("rebalanced")

	// The first server restarts. Its clients move to the second, and its row goes with
	// it: an ephemeral server does not stay listed as disconnected.
	firstIDs := connectedServers(t, ctx, towerURL, token, "kubernetes-01")
	first.cancel()
	<-first.done
	waitForBalance(t, ctx, towerURL, token, exporters)
	if rows := serverRows(t, ctx, towerURL, token, firstIDs[0]); rows != 0 {
		t.Fatalf("stopped ephemeral server %s is still listed", firstIDs[0])
	}
	everyTunnelWorks("one server left")

	// It comes back under a new identity and is given its share again.
	first = start("kubernetes-01")
	if again := connectedServers(t, ctx, towerURL, token, "kubernetes-01"); again[0] == firstIDs[0] {
		t.Fatal("a restarted ephemeral server reused its old identity")
	}
	waitForBalance(t, ctx, towerURL, token, 3, 3)
	everyTunnelWorks("restarted")
	if lb.misrouted(t, ctx, towerURL, token) == 0 {
		t.Fatal("no connection was forwarded between servers; the balancer never misrouted")
	}
}

// An ephemeral server that vanished without deleting itself is removed once it has been
// gone for the server grace, while one that stays connected keeps its row.
func TestEphemeralServerIsReapedOnlyOnceItIsGone(t *testing.T) {
	const token = "test-token"
	grace := 600 * time.Millisecond
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token, ServerGrace: config.Duration(grace)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	vanished, err := rest.RegisterServer(ctx, protocol.RegisterServerRequest{Name: "vanished", Ephemeral: true})
	if err != nil {
		t.Fatal(err)
	}
	startServerAgentCfg(t, ctx, config.ServerConfig{
		TowerURL: towerURL, Token: token, Name: "alive", Ephemeral: true, WSListen: "127.0.0.1:0",
	})
	waitFor(t, func() bool { return len(connectedServers(t, ctx, towerURL, token, "alive")) == 1 },
		"the live server to connect")

	waitFor(t, func() bool { return serverRows(t, ctx, towerURL, token, vanished.ID) == 0 },
		"the vanished server to be reaped")
	time.Sleep(3 * grace)
	if len(connectedServers(t, ctx, towerURL, token, "alive")) != 1 {
		t.Fatal("a connected ephemeral server was reaped")
	}
}

func listServers(t *testing.T, ctx context.Context, towerURL, token string) []protocol.ServerInfo {
	t.Helper()
	list, _ := apiGet[protocol.ListServersResponse](t, ctx, towerURL, token, "/v1/servers")
	return list.Servers
}

func connectedServers(t *testing.T, ctx context.Context, towerURL, token, name string) []string {
	t.Helper()
	var ids []string
	for _, s := range listServers(t, ctx, towerURL, token) {
		if s.Name == name && s.Connected && len(s.Endpoints) > 0 {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

func serverRows(t *testing.T, ctx context.Context, towerURL, token, id string) int {
	t.Helper()
	n := 0
	for _, s := range listServers(t, ctx, towerURL, token) {
		if s.ID == id {
			n++
		}
	}
	return n
}

// attachments counts the exporting clients per server, as clients report them.
func attachments(t *testing.T, ctx context.Context, towerURL, token string) map[string]int {
	t.Helper()
	list, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients?limit=0")
	out := map[string]int{}
	for _, c := range list.Clients {
		if c.ServerID != "" {
			out[c.ServerID]++
		}
	}
	return out
}

func attachedTotal(loads map[string]int) int {
	total := 0
	for _, n := range loads {
		total += n
	}
	return total
}

// waitForBalance waits until the connected servers carry exactly the given loads, in
// any order, and every server's reported load agrees.
func waitForBalance(t *testing.T, ctx context.Context, towerURL, token string, want ...int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var got map[string]int
	for time.Now().Before(deadline) {
		got = attachments(t, ctx, towerURL, token)
		var loads []int
		for _, s := range listServers(t, ctx, towerURL, token) {
			if s.Connected && !s.Draining {
				loads = append(loads, got[s.ID])
			}
		}
		if sameLoads(loads, want) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("server loads = %v, want %v", got, want)
}

func sameLoads(got, want []int) bool {
	if len(got) != len(want) {
		return false
	}
	count := map[int]int{}
	for _, n := range got {
		count[n]++
	}
	for _, n := range want {
		count[n]--
	}
	for _, c := range count {
		if c != 0 {
			return false
		}
	}
	return true
}

// loadBalancer is a round-robin websocket balancer in front of several servers, routing
// only to backends whose /health is 200 -- what a Kubernetes Service does with
// readiness. It knows nothing about mole.
type loadBalancer struct {
	url      string
	mu       sync.Mutex
	backends []string // ports
	next     int
	landings []landing
}

func startLoadBalancer(t *testing.T) *loadBalancer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lb := &loadBalancer{url: "ws://" + ln.Addr().String() + "/data"}
	srv := &http.Server{Handler: lb}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return lb
}

func (lb *loadBalancer) add(port string) {
	lb.mu.Lock()
	lb.backends = append(lb.backends, port)
	lb.mu.Unlock()
}

func (lb *loadBalancer) remove(port string) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	for i, p := range lb.backends {
		if p == port {
			lb.backends = append(lb.backends[:i], lb.backends[i+1:]...)
			return
		}
	}
}

// pick returns the next ready backend in turn.
func (lb *loadBalancer) pick() (string, bool) {
	lb.mu.Lock()
	ports := append([]string(nil), lb.backends...)
	start := lb.next
	lb.next++
	lb.mu.Unlock()
	for i := range ports {
		port := ports[(start+i)%len(ports)]
		resp, err := http.Get("http://127.0.0.1:" + port + "/health")
		if err != nil {
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return port, true
		}
	}
	return "", false
}

func (lb *loadBalancer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	port, ok := lb.pick()
	if !ok {
		http.Error(w, "no ready backend", http.StatusServiceUnavailable)
		return
	}
	if id := r.URL.Query().Get("server"); id != "" {
		lb.mu.Lock()
		lb.landings = append(lb.landings, landing{port: port, server: id})
		lb.mu.Unlock()
	}
	backend, _ := url.Parse("http://127.0.0.1:" + port)
	httputil.NewSingleHostReverseProxy(backend).ServeHTTP(w, r)
}

type landing struct{ port, server string }

// misrouted counts connections the balancer handed to a server other than the one
// their address named, among the servers still running -- each of which had to be
// forwarded to reach its server.
func (lb *loadBalancer) misrouted(t *testing.T, ctx context.Context, towerURL, token string) int {
	t.Helper()
	ports := map[string]string{} // server id -> port, from its peer URL
	for _, s := range listServers(t, ctx, towerURL, token) {
		if u, err := url.Parse(s.PeerURL); err == nil && s.PeerURL != "" {
			ports[s.ID] = u.Port()
		}
	}
	lb.mu.Lock()
	defer lb.mu.Unlock()
	n := 0
	for _, l := range lb.landings {
		if port, ok := ports[l.server]; ok && port != l.port {
			n++
		}
	}
	return n
}

// A server rides out a brief loss of the tower -- here the tower restarting -- and
// rejoins under the same identity instead of exiting.
func TestServerRejoinsAfterTheTowerRestarts(t *testing.T) {
	const token = "test-token"
	addr := freePort(t)
	cfg := config.TowerConfig{
		Listen:         addr,
		Database:       filepath.Join(t.TempDir(), "tower.db"),
		BootstrapToken: token,
		ServerGrace:    config.Duration(time.Minute),
	}
	startAt := func() *tower.Server {
		srv, err := tower.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = srv.Listen() }()
		waitReachable(t, addr)
		return srv
	}
	first := startAt()
	towerURL := "http://" + addr
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.New(config.ServerConfig{
			TowerURL: towerURL, Token: token, Name: "survivor", Ephemeral: true,
			WSListen: "127.0.0.1:0", DisableWebRTC: true,
		}).Run(ctx)
	}()
	waitFor(t, func() bool { return len(connectedServers(t, ctx, towerURL, token, "survivor")) == 1 },
		"the server to connect")
	before := connectedServers(t, ctx, towerURL, token, "survivor")[0]

	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := startAt()
	defer func() { _ = second.Shutdown(context.Background()) }()

	waitFor(t, func() bool {
		ids := connectedServers(t, ctx, towerURL, token, "survivor")
		return len(ids) == 1 && ids[0] == before
	}, "the server to rejoin under its own identity")
	select {
	case <-done:
		t.Fatal("the server exited instead of rejoining")
	default:
	}
}
