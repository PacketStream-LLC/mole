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

	// Register every auth provider enabled in this build. Which providers are
	// compiled in is controlled by build tags on the import files in that package.
	_ "github.com/PacketStream-LLC/mole/pkg/auth/providers"
)

// Server is the mole tower: a control-plane-only orchestration server. It hosts
// a REST API (huma/fiber) for registration, listing and auth, plus per-agent
// RPC websockets used to broker direct client<->client data connections (and,
// in relayed mode, hand off to a server). The tower never carries tunnel
// bytes.
type Server struct {
	cfg      config.TowerConfig
	db       *gorm.DB
	own      ownership.Store
	hub      *hub
	app      *fiber.App
	resolver auth.Resolver
	// providerName selects a registered provider; empty means fall back to the
	// local provider.
	providerName string
	// activeProvider records which provider actually supplied the resolver and
	// store, for reporting on /v1/info.
	activeProvider string
	// provider is the constructed provider, kept so the auth endpoints can use its
	// optional capabilities (password sign-in, method discovery).
	provider     auth.Provider
	rpcTickets   ticketStore
	rpcTicketTTL time.Duration

	// cluster is nil for a tower on its own; see cluster.go.
	cluster *cluster

	// mover tracks clients being moved between servers, by a drain or a rebalance.
	mover *mover

	// traffic keeps the relayed-traffic statistics servers report.
	traffic *trafficState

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

// WithResolver injects a vendor-provided auth Resolver. When unset, the tower
// falls back to the database-backed resolver in pkg/auth/local (the Token
// table). Real deployments inject their own Resolver here (e.g. resolving an
// owner from a X-Project-Id header) so mole core stays vendor-independent.
func WithResolver(r auth.Resolver) Option {
	return func(s *Server) { s.resolver = r }
}

// WithOwnership injects a vendor-provided ownership Store: the authority over
// which resources belong to which owner. When unset, the tower keeps the relation
// in its own database (owner_id columns).
//
// A vendor store is expected to be the same service that authorizes principals,
// so the tower registers each resource with it on creation and then asks it
// ownership questions. Pair it with WithResolver: the Resolver decides the owner
// id, the Store records and enforces it.
func WithOwnership(o ownership.Store) Option {
	return func(s *Server) { s.own = o }
}

// WithProvider selects a registered auth provider by name, supplying both the
// resolver and the ownership store as a matched pair.
//
// This is the normal way to choose a build line: the provider must be compiled in
// (see pkg/auth/providers), and which providers are compiled in is controlled by
// build tags. WithResolver and WithOwnership remain available for tests and
// embedders that construct their own pieces directly; when combined, the explicit
// options win.
func WithProvider(name string) Option {
	return func(s *Server) { s.providerName = name }
}

// WithRPCTicketTTL overrides the short lifetime of registration-issued RPC tickets.
// It is primarily useful for focused expiry tests; production uses 30 seconds.
func WithRPCTicketTTL(ttl time.Duration) Option {
	return func(s *Server) { s.rpcTicketTTL = ttl }
}

// New constructs a tower server, opening the database and running migrations.
func New(cfg config.TowerConfig, opts ...Option) (*Server, error) {
	// Reject a wildcard CORS origin rather than silently sending credentialed
	// responses to any site. Browsers forbid "*" with credentials anyway, so this
	// turns a confusing runtime failure into a clear startup error.
	for _, origin := range cfg.CORSOrigins {
		if strings.TrimSpace(origin) == "*" {
			return nil, fmt.Errorf("tower: cors_origins must list concrete origins, not \"*\": " +
				"the API is credentialed and a wildcard would let any site call it as the signed-in user")
		}
	}

	// Refuse a negative ephemeral timeout. It would put every lease in the past the
	// moment it was issued, so ephemeral clients would be reaped as fast as they
	// registered -- which presents as clients that will not stay connected, a very
	// long way from the setting that caused it.
	if cfg.Ephemeral < 0 {
		return nil, fmt.Errorf("tower: ephemeral must not be negative (got %s): "+
			"it would expire every lease before the client could renew it; use 0 to disable reaping",
			cfg.Ephemeral)
	}

	// Validate the external URL at startup rather than serving a value agents cannot
	// use. It is advertised for others to dial, so a malformed one is only discovered
	// when somebody copies it and fails.
	normalized, err := normalizeExternalURL(cfg.ExternalURL)
	if err != nil {
		return nil, err
	}
	cfg.ExternalURL = normalized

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

	// Seed the configured admin account BEFORE building the provider.
	//
	// The order decides whether the seed token is armed at all: the provider arms it
	// only when no admin exists, so an instance configured with both must already have
	// its account by then. Doing this afterwards would leave the seed credential live
	// on a deployment that was fully provisioned from the start.
	//
	// It runs against the local tables directly because there is no provider yet, and
	// is skipped unless the local provider is the one being selected.
	if err := seedAdminAccount(db, cfg, s.providerName); err != nil {
		return nil, err
	}

	// Build the selected provider unless BOTH halves were injected directly, in
	// which case there is nothing left for it to supply.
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
	if s.traffic, err = newTrafficState(cfg.Traffic, db); err != nil {
		if s.cluster != nil {
			s.cluster.close()
		}
		return nil, err
	}
	if s.cluster != nil {
		s.traffic.ledger = &clusterLedger{c: s.cluster}
		s.traffic.seqs = &clusterSeqs{c: s.cluster}
	}

	s.app = s.buildApp()
	return s, nil
}

// normalizeExternalURL checks the configured external URL and strips any trailing
// slash, so callers can join paths onto it without doubling one.
//
// Empty is valid and means "not configured": the UI falls back to the origin the
// browser used, which is correct for the common single-name deployment. What is
// rejected is a value that looks configured but cannot be dialed -- a missing scheme,
// or a host that is only a bind. Those fail at the moment somebody copies the address
// out of the UI, which is far from the mistake.
func normalizeExternalURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("tower: external_url %q is not a valid URL: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("tower: external_url %q needs an http:// or https:// scheme, "+
			"because it is the address agents dial (e.g. https://tower.example.com)", raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("tower: external_url %q names no host", raw)
	}
	// A bind is not an address. ":8080" or "0.0.0.0:8080" reaches nothing from
	// elsewhere, and advertising it would hand agents a value that cannot work.
	if host := u.Hostname(); host == "" || host == "0.0.0.0" || host == "::" {
		return "", fmt.Errorf("tower: external_url %q is a bind address, not a routable one: "+
			"it must name the host agents actually reach this tower at", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// seedAdminAccount creates the configured initial admin account when absent.
//
// The seed TOKEN is not handled here: the provider owns it, holds it in memory, and
// stops honouring it once an admin exists. Nothing about it is written to the
// database, so there is nothing here to create or clean up.
//
// It is only meaningful for the local provider. A deployment backed by an external
// identity service has no passwords for mole to seed, so it should leave these unset;
// seeding is skipped rather than failing, because the tables a vendor deployment uses
// may not exist.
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
	// Migrate first: this runs before the provider is built, so the account tables
	// may not exist yet. Migration is idempotent, and the provider runs it again.
	if err := local.Migrate(db); err != nil {
		return err
	}
	// EnsureUser leaves an existing account's password alone, so a restart never
	// silently resets a password the operator has since changed.
	_, err := local.EnsureUser(db, cfg.BootstrapAdmin, cfg.BootstrapAdminPassword, true)
	return err
}

// Listen starts serving on the configured address. It blocks until the server
// stops.
func (s *Server) Listen() error {
	// Announce the kill switch. It makes tunnels stop working by design, so an
	// operator reading "no path" in a consumer's log needs this in the tower's.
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
	// Behind an L4 load balancer every connection opens with a PROXY header, which
	// names the client the request log and anything reading c.IP() should see.
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	return s.app.Listener(transport.RequireProxyHeaders(ln), listenCfg)
}

// Shutdown gracefully stops the server and waits for its background reaper.
func (s *Server) Shutdown(ctx context.Context) error {
	waits := s.stopBackground()
	// The RPC sockets are hijacked, so shutting the HTTP server down leaves them open;
	// close them so every agent learns the tower went away and can rejoin another.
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

// stopBackground cancels the reaper and the rebalancer, returning what to wait on.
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
	// Traffic goes last and is waited on like the rest, so what is buffered is written
	// before the process exits.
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
