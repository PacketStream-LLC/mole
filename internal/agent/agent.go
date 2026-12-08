package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

var ErrNotOpen = errors.New("agent: rpc channel is not open")

// ErrForgotten means the tower answered and no longer knows this agent's identity.
// Reconnecting under it cannot work, and taking a new one would become a different
// client than the one an operator removed.
var ErrForgotten = errors.New("agent: the tower no longer knows this identity")

// hostName is the name a client reports when it was not given one. The tower keeps a
// rename made in the console over whatever the client reports.
func hostName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

type Config struct {
	TowerURL   string
	Authorize  auth.AuthorizeHook
	Role       protocol.Role
	Name       string
	StateFile  string
	Ephemeral  bool
	ICEServers []string
}

type Agent struct {
	cfg  Config
	rest *towerclient.REST
	// rpc is replaced when a server reopens its channel after a drop, while other
	// goroutines are sending on it, so it is read through currentRPC.
	rpcMu sync.RWMutex
	rpc   *towerclient.RPC
	// hello and handlers are what the channel was last opened with, so Reconnect can
	// open it again the same way.
	hello      towerclient.HelloInfo
	handlers   towerclient.Handlers
	signaler   *towerclient.Signaler
	pool       *transport.Pool
	brokers    *brokerCache
	id         string
	assignment []protocol.TunnelAssignment
	// lease is an ephemeral client's renewal schedule; nil for everyone else.
	lease *protocol.Lease
}

func Register(ctx context.Context, cfg Config) (*Agent, error) {
	if cfg.Role == "" {
		cfg.Role = protocol.RoleClient
	}
	if cfg.Role == protocol.RoleClient && cfg.Name == "" {
		cfg.Name = hostName()
	}
	if cfg.Authorize == nil {
		cfg.Authorize = auth.BearerAuthorizer("")
	}
	a := &Agent{
		cfg:     cfg,
		rest:    towerclient.NewREST(cfg.TowerURL, cfg.Authorize),
		pool:    transport.NewPool(),
		brokers: newBrokerCache(),
	}

	st, err := config.LoadState(cfg.StateFile)
	if err != nil {
		return nil, err
	}
	storedID := st.ID
	if cfg.Ephemeral {
		storedID = ""
	}
	if err := a.register(ctx, storedID); err != nil {
		return nil, fmt.Errorf("register %s: %w", cfg.Role, err)
	}
	if !cfg.Ephemeral {
		if err := config.SaveState(cfg.StateFile, config.AgentState{ID: a.id}); err != nil {
			return nil, err
		}
	}
	a.signaler = towerclient.NewSignaler(a.id)
	return a, nil
}

func (a *Agent) register(ctx context.Context, storedID string) error {
	err := a.registerAs(ctx, storedID)
	if err != nil && storedID != "" && towerclient.NotFound(err) {
		err = a.registerAs(ctx, "")
	}
	return err
}

func (a *Agent) registerAs(ctx context.Context, id string) error {
	if a.cfg.Role == protocol.RoleServer {
		resp, err := a.rest.RegisterServer(ctx, protocol.RegisterServerRequest{
			ID: id, Name: a.cfg.Name, Ephemeral: a.cfg.Ephemeral,
		})
		if err != nil {
			return err
		}
		a.id = resp.ID
		return nil
	}
	resp, err := a.rest.RegisterClient(ctx, protocol.RegisterClientRequest{
		ID: id, Name: a.cfg.Name, Ephemeral: a.cfg.Ephemeral,
	})
	if err != nil {
		return err
	}
	a.id = resp.ID
	a.assignment = resp.Tunnels
	a.lease = resp.Lease
	return nil
}

func (a *Agent) Open(ctx context.Context, hello towerclient.HelloInfo, handlers towerclient.Handlers) error {
	if len(hello.Transports) == 0 {
		hello.Transports = transport.Available()
	}
	rpc, err := towerclient.DialRPC(ctx, a.cfg.TowerURL, a.cfg.Role, a.id, a.cfg.Authorize, hello, handlers)
	if err != nil {
		return fmt.Errorf("dial rpc: %w", err)
	}
	a.rpcMu.Lock()
	a.rpc = rpc
	a.hello, a.handlers = hello, handlers
	a.rpcMu.Unlock()
	a.signaler.Attach(rpc)
	go keepAlive(rpc)
	if a.lease != nil && a.lease.RenewAfterSeconds > 0 {
		go a.renewLease(rpc, a.lease.RenewAfterSeconds)
	}
	return nil
}

// KeepaliveInterval is how often an open RPC channel is pinged. Proxies in front of a
// tower cut a WebSocket that is idle for about a minute. A var so tests can shorten it.
var KeepaliveInterval = 20 * time.Second

// keepAlive pings the tower until the channel closes. An unanswered ping closes the
// channel, which hands it to the caller's reconnect before the next write fails.
func keepAlive(rpc *towerclient.RPC) {
	t := time.NewTicker(KeepaliveInterval)
	defer t.Stop()
	for {
		select {
		case <-rpc.Closed():
			return
		case <-t.C:
		}
		if err := rpc.Ping(context.Background()); err != nil {
			logs.Debugf("tower did not answer a keepalive, dropping the channel: %v", err)
			_ = rpc.Close()
			return
		}
	}
}

// renewLease keeps an ephemeral client's lease alive while this channel is open, so
// the tower does not reap the client mid-use. A reconnect starts a new one.
func (a *Agent) renewLease(rpc *towerclient.RPC, after float64) {
	for {
		select {
		case <-rpc.Closed():
			return
		case <-time.After(time.Duration(after * float64(time.Second))):
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		env, err := rpc.Request(ctx, protocol.MsgRenew, struct{}{})
		cancel()
		if err != nil {
			// The tower reaps a lapsed lease and drops this channel, so only log it.
			logs.Warnf("could not renew this ephemeral client's lease: %v", err)
			continue
		}
		var renewed protocol.RenewedPayload
		if json.Unmarshal(env.Payload, &renewed) == nil && renewed.Lease.RenewAfterSeconds > 0 {
			after = renewed.Lease.RenewAfterSeconds
		}
	}
}

// Reconnect reopens a dropped RPC channel under the same identity, retrying with
// backoff until the tower is back. A client first registers again under its id, which
// brings back its tunnel assignment; the tower refusing that id returns ErrForgotten.
// An ephemeral client cannot re-register by id, so it only reopens.
func (a *Agent) Reconnect(ctx context.Context) error {
	backoff := 500 * time.Millisecond
	for {
		err := a.rejoin(ctx)
		if err == nil || errors.Is(err, ErrForgotten) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, reconnectBackoffMax)
	}
}

// reconnectBackoffMax caps the wait between attempts, so an agent is back within
// seconds of the tower returning.
const reconnectBackoffMax = 15 * time.Second

func (a *Agent) rejoin(ctx context.Context) error {
	if a.cfg.Role == protocol.RoleClient && !a.cfg.Ephemeral {
		if err := a.registerAs(ctx, a.id); err != nil {
			if towerclient.NotFound(err) {
				return ErrForgotten
			}
			return err
		}
	}
	a.rpcMu.RLock()
	hello, handlers := a.hello, a.handlers
	a.rpcMu.RUnlock()
	return a.Open(ctx, hello, handlers)
}

func (a *Agent) currentRPC() *towerclient.RPC {
	a.rpcMu.RLock()
	defer a.rpcMu.RUnlock()
	return a.rpc
}

func (a *Agent) ID() string { return a.id }

func (a *Agent) Role() protocol.Role { return a.cfg.Role }

func (a *Agent) REST() *towerclient.REST { return a.rest }

func (a *Agent) RPC() *towerclient.RPC { return a.currentRPC() }

func (a *Agent) Signaler() *towerclient.Signaler { return a.signaler }

func (a *Agent) ICEServers() []string { return a.cfg.ICEServers }

func (a *Agent) Assignment() []protocol.TunnelAssignment { return a.assignment }

func (a *Agent) Closed() <-chan struct{} {
	rpc := a.currentRPC()
	if rpc == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return rpc.Closed()
}

func (a *Agent) Send(msgType protocol.MessageType, payload any) error {
	rpc := a.currentRPC()
	if rpc == nil {
		return ErrNotOpen
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return rpc.Send(protocol.Envelope{Type: msgType, Payload: raw})
}

func Request[Resp any](ctx context.Context, a *Agent, msgType protocol.MessageType, req any) (Resp, error) {
	rpc := a.currentRPC()
	if rpc == nil {
		var zero Resp
		return zero, ErrNotOpen
	}
	return towerclient.Call[Resp](ctx, rpc, msgType, req)
}

func (a *Agent) ListTunnels(ctx context.Context, query string) ([]protocol.TunnelInfo, error) {
	resp, err := a.rest.ListTunnels(ctx, query)
	if err != nil {
		return nil, err
	}
	return resp.Tunnels, nil
}

func (a *Agent) Close() error {
	a.pool.Close()
	if rpc := a.currentRPC(); rpc != nil {
		return rpc.Close()
	}
	return nil
}
