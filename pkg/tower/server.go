package tower

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/transport"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	// Registers the auth providers compiled into this build; build tags in that package
	// select them.
	_ "github.com/PacketStream-LLC/mole/pkg/auth/providers"
)

// Server is the mole tower, the control plane. It serves the REST API and the
// per-agent RPC websockets that broker sessions, and never carries tunnel bytes.
type Server struct {
	cfg      config.TowerConfig
	db       *gorm.DB
	own      ownership.Store
	hub      *hub
	app      *fiber.App
	resolver auth.Resolver
	// providerName selects a registered provider; empty means the local one.
	providerName string
	// activeProvider is the provider in use, reported on /v1/info.
	activeProvider string
	// provider is kept for its optional capabilities (password sign-in, method discovery).
	provider     auth.Provider
	rpcTickets   ticketStore
	rpcTicketTTL time.Duration

	// cluster is nil for a tower on its own; see cluster.go.
	cluster *cluster

	// mover tracks clients being moved between servers, by a drain or a rebalance.
	mover *mover

	// traffic keeps the relayed-traffic statistics servers report.
	traffic *trafficState
	// budgets meter the relayed path; see RelayBudget.
	budgets []RelayBudget

	lifecycleMu     sync.Mutex
	reaperCancel    context.CancelFunc
	reaperDone      chan struct{}
	rebalanceCancel context.CancelFunc
	rebalanceDone   chan struct{}
	sweepCancel     context.CancelFunc
	sweepDone       chan struct{}
	stopped         bool
}

// Option configures a Server during construction.
type Option func(*Server)

// WithResolver injects an auth Resolver. The default is the database-backed one in
// pkg/auth/local.
func WithResolver(r auth.Resolver) Option {
	return func(s *Server) { s.resolver = r }
}

// WithOwnership injects the ownership Store that decides which resources belong to
// which owner. The default keeps the relation in the tower's database.
func WithOwnership(o ownership.Store) Option {
	return func(s *Server) { s.own = o }
}

// WithProvider selects a compiled-in auth provider by name (see pkg/auth/providers).
// WithResolver and WithOwnership win over it.
func WithProvider(name string) Option {
	return func(s *Server) { s.providerName = name }
}

// WithRPCTicketTTL overrides the lifetime of registration-issued RPC tickets. The
// default is 30 seconds.
func WithRPCTicketTTL(ttl time.Duration) Option {
	return func(s *Server) { s.rpcTicketTTL = ttl }
}

// New constructs a tower server, opening the database and running migrations.
func New(cfg config.TowerConfig, opts ...Option) (*Server, error) {
	// The API is credentialed and browsers refuse "*" with credentials, so fail at startup.
	for _, origin := range cfg.CORSOrigins {
		if strings.TrimSpace(origin) == "*" {
			return nil, fmt.Errorf("tower: cors_origins must list concrete origins, not \"*\": " +
				"the API is credentialed and a wildcard would let any site call it as the signed-in user")
		}
	}

	// A negative timeout would expire every lease as it is issued.
	if cfg.Ephemeral < 0 {
		return nil, fmt.Errorf("tower: ephemeral must not be negative (got %s): "+
			"it would expire every lease before the client could renew it; use 0 to disable reaping",
			cfg.Ephemeral)
	}

	// The external URL is advertised for agents to dial, so a bad one fails here.
	normalized, err := normalizeURL("external_url", cfg.ExternalURL)
	if err != nil {
		return nil, err
	}
	cfg.ExternalURL = normalized
	// The console URL is handed to people's browsers, so a bad one fails here too.
	if cfg.ConsoleURL, err = normalizeURL("console_url", cfg.ConsoleURL); err != nil {
		return nil, err
	}

	db, err := openDB(cfg.Database)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:          cfg,
		db:           db,
		hub:          newHub(),
		mover:        newMover(),
		rpcTicketTTL: defaultRPCTicketTTL,
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.rpcTicketTTL <= 0 {
		return nil, fmt.Errorf("tower: RPC ticket TTL must be positive")
	}
	s.rpcTickets = newRPCTicketStore(s.rpcTicketTTL)
	if s.cluster, err = newCluster(cfg.Valkey, s.hub); err != nil {
		return nil, err
	}
	if s.cluster != nil {
		s.rpcTickets = &clusterTickets{c: s.cluster, ttl: s.rpcTicketTTL}
	}

	// The admin account is seeded before the provider is built: the provider arms the
	// seed token only when no admin exists.
	if err := seedAdminAccount(db, cfg, s.providerName); err != nil {
		return nil, err
	}

	// A provider has nothing to supply when both halves were injected.
	if s.resolver == nil || s.own == nil {
		name := s.providerName
		if name == "" {
			name = cfg.AuthProvider
		}
		if name == "" {
			name = local.Name
		}
		p, err := auth.New(name, auth.Deps{DB: db, SeedToken: cfg.BootstrapToken})
		if err != nil {
			return nil, err
		}
		s.activeProvider = p.Name()
		s.provider = p
		// Explicit options win over the provider's own pieces.
		if s.resolver == nil {
			s.resolver = p.Resolver()
		}
		if s.own == nil {
			s.own = p.Ownership()
		}
	}

	if _, err := transport.ParseTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, err
	}

	// Last, so a failure above leaves no backend connection or goroutine behind.
	if s.traffic, err = newTrafficState(cfg.Traffic, db, s.chargeRelay); err != nil {
		if s.cluster != nil {
			s.cluster.close()
		}
		return nil, err
	}
	if gib := cfg.Traffic.RelayQuotaGiB; gib > 0 {
		q, err := newQuotaBudget(gib, s.traffic.query)
		if err != nil {
			s.traffic.close()
			if s.cluster != nil {
				s.cluster.close()
			}
			return nil, err
		}
		s.budgets = append([]RelayBudget{q}, s.budgets...)
	}
	if s.cluster != nil {
		s.traffic.ledger = &clusterLedger{c: s.cluster}
		s.traffic.seqs = &clusterSeqs{c: s.cluster}
	}

	s.app = s.buildApp()
	return s, nil
}

// normalizeURL validates a URL this tower advertises (the setting called name) and strips
// a trailing slash. Empty means not configured.
func normalizeURL(name, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("tower: %s %q is not a valid URL: %w", name, raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("tower: %s %q needs an http:// or https:// scheme "+
			"(e.g. https://tower.example.com)", name, raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("tower: %s %q names no host", name, raw)
	}
	// A bind address such as 0.0.0.0:8080 reaches nothing from elsewhere.
	if host := u.Hostname(); host == "" || host == "0.0.0.0" || host == "::" {
		return "", fmt.Errorf("tower: %s %q is a bind address, not a routable one: "+
			"it must name the host it is actually reached at", name, raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// seedAdminAccount creates the configured initial admin account when absent. Only
// the local provider has passwords to seed.
func seedAdminAccount(db *gorm.DB, cfg config.TowerConfig, providerName string) error {
	name := providerName
	if name == "" {
		name = cfg.AuthProvider
	}
	if name == "" {
		name = local.Name
	}
	if name != local.Name {
		return nil
	}
	if cfg.BootstrapAdmin == "" || cfg.BootstrapAdminPassword == "" {
		return nil
	}
	// The provider is not built yet, so its tables may not exist. Migration is idempotent.
	if err := local.Migrate(db); err != nil {
		return err
	}
	// EnsureUser leaves an existing account's password alone, so a restart does not
	// reset it.
	_, err := local.EnsureUser(db, cfg.BootstrapAdmin, cfg.BootstrapAdminPassword, true)
	return err
}

// Listen serves on the configured address and blocks until the server stops.
func (s *Server) Listen() error {
	// Tunnels fail by design under the kill switch, so the tower's log says it is on.
	if s.cfg.DisableRelay {
		logs.Warnf("the relayed path is administratively disabled: relayed tunnels are " +
			"refused and \"direct\" tunnels have no fallback when ICE cannot negotiate")
	}
	if s.cluster != nil {
		if err := s.cluster.start(); err != nil {
			return err
		}
	}
	s.startEphemeralReaper()
	s.startRebalancer()
	s.startServerSweeper()
	defer func() {
		for _, done := range s.stopBackground() {
			<-done
		}
	}()
	listenCfg := fiber.ListenConfig{DisableStartupMessage: true}
	if !s.cfg.ProxyProtocol {
		return s.app.Listen(s.cfg.Listen, listenCfg)
	}
	// Behind an L4 load balancer every connection opens with a PROXY header naming the
	// real client.
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	return s.app.Listener(transport.RequireProxyHeaders(ln), listenCfg)
}

// Shutdown gracefully stops the server and its background work.
func (s *Server) Shutdown(ctx context.Context) error {
	waits := s.stopBackground()
	// The RPC sockets are hijacked and survive the HTTP shutdown; closing them lets
	// agents rejoin another tower.
	s.hub.disconnectAll()
	err := s.app.ShutdownWithContext(ctx)
	if s.cluster != nil {
		s.cluster.stop()
	}
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
			return err
		}
	}
	return err
}

// stopBackground cancels the background loops and returns what to wait on.
func (s *Server) stopBackground() []chan struct{} {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.stopped = true
	var waits []chan struct{}
	for _, bg := range []struct {
		cancel context.CancelFunc
		done   chan struct{}
	}{{s.reaperCancel, s.reaperDone}, {s.rebalanceCancel, s.rebalanceDone}, {s.sweepCancel, s.sweepDone}} {
		if bg.cancel != nil {
			bg.cancel()
		}
		if bg.done != nil {
			waits = append(waits, bg.done)
		}
	}
	// Traffic is waited on like the rest, so buffered samples are written before exit.
	if s.traffic != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.traffic.close()
		}()
		waits = append(waits, done)
	}
	return waits
}

// App exposes the underlying fiber app (used by integration tests).
func (s *Server) App() *fiber.App { return s.app }
