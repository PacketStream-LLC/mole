package transport

// WebRTC tunnel transport.
//
// A peer of websocket and tcp, not a fallback for them: it carries the same yamux
// session, and nothing above this package can tell which transport a tunnel is using.
// Always compiled in; whether it is USED is decided at runtime by config and by
// whether a Signaler is available.
//
// What distinguishes it is that it needs NO reachable port. websocket and tcp both
// require the far side to accept an inbound connection on an address it can advertise;
// ICE instead has both peers gather candidates and negotiate a path, hole punching to
// a direct one where possible and falling back to a TURN relay. That makes it the
// broadest-reaching option -- including for an agent behind symmetric NAT, which
// cannot use the other two no matter what it advertises.
//
// The trade is CPU: SCTP over mandatory DTLS is not a cheaper wire than websocket, and
// raw tcp is cheaper than both. It is preferred first because a tunnel that connects
// beats one that would have been marginally faster.
//
// It needs no PublicIP either. ICE gathers server-reflexive candidates via STUN, so the
// routable address is DISCOVERED rather than configured -- the one case where the
// undiscoverable-address problem solves itself.
//
// Its advertised Address is the agent's own id, not a host:port: a peer reaches it by
// signaling through the tower, not by connecting to an address. That only works
// because Endpoint.Address is opaque to everything above this file.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/PacketStream-LLC/mole/internal/logs"
)

func init() { Register(&webrtcTransport{}) }

// defaultSTUN is a public STUN server, used when none is configured. STUN only
// reveals the agent's own reflexive address; no tunnel bytes pass through it.
var defaultSTUN = []string{"stun:stun.l.google.com:19302"}

// handshakeTimeout bounds ICE negotiation. Hole punching either succeeds quickly or
// needs a relay, so waiting longer mainly delays falling back to another transport.
const handshakeTimeout = 20 * time.Second

// signalKind distinguishes the messages in the handshake. Both sides trade SDP once,
// then stream candidates until connected.
type signalKind string

const (
	signalOffer     signalKind = "offer"
	signalAnswer    signalKind = "answer"
	signalCandidate signalKind = "candidate"
)

// webrtcSignal is this transport's own wire format, carried opaquely by the tower.
type webrtcSignal struct {
	Kind signalKind `json:"kind"`
	// Session is the id the CALLER chose for this handshake. The callee echoes it so
	// both sides scope their candidate exchange to the same conversation, which is
	// what keeps concurrent connections between the same pair from interleaving.
	Session string `json:"session"`
	// SDP is set for offer and answer.
	SDP string `json:"sdp,omitempty"`
	// Candidate is set for candidate messages.
	Candidate *webrtc.ICECandidateInit `json:"candidate,omitempty"`
}

type webrtcTransport struct {
	mu sync.Mutex
	// apis holds one pion API per ICE bind set, keyed by iceBind.key.
	apis map[string]*webrtc.API
}

func (t *webrtcTransport) Name() string { return NameWebRTC }

// peerAPI returns the pion API for an ICE bind set, configured to hand out DETACHED
// data channels.
//
// Detaching is what makes a data channel an io.ReadWriteCloser instead of a message
// callback, which is what lets yamux run over it unchanged -- so every transport
// presents the same Session semantics regardless of wire protocol. It must be enabled
// on the API, not per channel, hence the shared instances. The bind set lives there
// too, which is why there is one per set rather than one in all.
func (t *webrtcTransport) peerAPI(bind iceBind) *webrtc.API {
	t.mu.Lock()
	defer t.mu.Unlock()
	if api, ok := t.apis[bind.key]; ok {
		return api
	}
	var se webrtc.SettingEngine
	se.DetachDataChannels()
	bind.apply(&se)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	if t.apis == nil {
		t.apis = make(map[string]*webrtc.API)
	}
	t.apis[bind.key] = api
	return api
}

const maxPendingOffers = 32

func iceConfig(servers []string) webrtc.Configuration {
	if len(servers) == 0 {
		servers = defaultSTUN
	}
	ice := make([]webrtc.ICEServer, 0, len(servers))
	for _, raw := range servers {
		ice = append(ice, iceServer(raw))
	}
	return webrtc.Configuration{ICEServers: ice}
}

func iceServer(raw string) webrtc.ICEServer {
	scheme, rest, ok := strings.Cut(raw, ":")
	at := strings.LastIndex(rest, "@")
	if !ok || at < 0 || (scheme != "turn" && scheme != "turns") {
		return webrtc.ICEServer{URLs: []string{raw}}
	}
	userinfo, host := rest[:at], rest[at+1:]
	sep := strings.LastIndex(userinfo, ":")
	if sep < 0 {
		return webrtc.ICEServer{URLs: []string{raw}}
	}
	return webrtc.ICEServer{
		URLs:       []string{scheme + ":" + host},
		Username:   unescape(userinfo[:sep]),
		Credential: unescape(userinfo[sep+1:]),
	}
}

func unescape(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Listen makes this agent answerable to WebRTC offers.
//
// There is nothing to bind: ICE allocates its own sockets per connection. What this
// really does is start watching the signaling channel for offers, so "listening" here
// means "reachable by signaling". Without a Signaler it declines, and the tunnel connection
// treats that as this transport being unavailable and moves on.
func (t *webrtcTransport) Listen(cfg ListenConfig) (Listener, error) {
	if cfg.Signaler == nil {
		return nil, fmt.Errorf("transport: webrtc needs a signaling channel to accept connections")
	}
	// Resolve every bind set before subscribing, so a bad address fails the listener
	// at startup instead of every handshake that would have used it.
	bind, err := parseICEBind(cfg.ICEBind)
	if err != nil {
		return nil, err
	}
	byRole := make(map[string]*webrtc.API, len(cfg.ICEBindByRole))
	for role, raw := range cfg.ICEBindByRole {
		b, err := parseICEBind(raw)
		if err != nil {
			return nil, fmt.Errorf("%w (for %s peers)", err, role)
		}
		byRole[role] = t.peerAPI(b)
	}

	// A session-less subscription: offers arrive before any session exists on this
	// side, so the dialer's session id is what scopes each subsequent exchange.
	msgs, release, err := cfg.Signaler.Recv("", "")
	if err != nil {
		return nil, err
	}

	l := &webrtcListener{
		api:      t.peerAPI(bind),
		byRole:   byRole,
		accept:   cfg.AcceptRoles,
		ice:      iceConfig(cfg.ICEServers),
		signaler: cfg.Signaler,
		release:  release,
		sessions: make(chan Session, 4),
		pending:  make(chan struct{}, maxPendingOffers),
		done:     make(chan struct{}),
		endpoint: Endpoint{
			Transport: NameWebRTC,
			// The agent's own id: a peer reaches it by signaling, not by address.
			Address: cfg.Signaler.AgentID(),
		},
	}
	go l.acceptOffers(msgs)
	return l, nil
}

type webrtcListener struct {
	// api meets a peer whose role has no entry in byRole.
	api    *webrtc.API
	byRole map[string]*webrtc.API
	// accept limits which peer roles are answered; nil answers everyone.
	accept   []string
	ice      webrtc.Configuration
	signaler Signaler
	release  func()
	sessions chan Session
	pending  chan struct{}
	done     chan struct{}
	closing  sync.Once
	endpoint Endpoint
}

// acceptOffers answers each inbound offer on its own goroutine, so a slow or failed
// handshake never blocks the next peer.
func (l *webrtcListener) acceptOffers(msgs <-chan SignalMessage) {
	for {
		select {
		case <-l.done:
			return
		case msg, ok := <-msgs:
			if !ok {
				return
			}
			var sig webrtcSignal
			if err := json.Unmarshal(msg.Data, &sig); err != nil || sig.Kind != signalOffer {
				// Candidates for an in-flight handshake are delivered on that
				// handshake's own session subscription, not here.
				continue
			}
			if msg.From == "" || sig.Session == "" || sig.Session != msg.Session {
				continue
			}
			if l.accept != nil && !slices.Contains(l.accept, msg.FromRole) {
				logs.Debugf("webrtc: ignoring an offer from %s, a %q peer this listener does not serve", msg.From, msg.FromRole)
				continue
			}
			select {
			case l.pending <- struct{}{}:
			default:
				continue
			}
			go func() {
				defer func() { <-l.pending }()
				if err := l.answer(msg, sig); err != nil {
					logs.Debugf("webrtc answer to %s failed: %v", msg.From, err)
				}
			}()
		}
	}
}

// answer completes the callee half: apply the offer, reply, trade candidates, and
// surface the resulting data channel as a Session.
func (l *webrtcListener) answer(msg SignalMessage, offer webrtcSignal) error {
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	defer cancel()

	api := l.api
	if byRole, ok := l.byRole[msg.FromRole]; ok {
		api = byRole
	}
	pc, err := api.NewPeerConnection(l.ice)
	if err != nil {
		return err
	}

	// Wait for the caller's data channel rather than creating one, so exactly one
	// side opens it.
	ch := make(chan *webrtc.DataChannel, 1)
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		select {
		case ch <- dc:
		default:
		}
	})

	sess, err := negotiate(ctx, negotiation{
		pc:          pc,
		signaler:    l.signaler,
		peer:        msg.From,
		sessionID:   offer.Session,
		remoteOffer: offer.SDP,
		channel:     ch,
	})
	if err != nil {
		_ = pc.Close()
		return err
	}

	select {
	case l.sessions <- sess:
	case <-l.done:
		_ = sess.Close()
	}
	return nil
}

func (l *webrtcListener) Accept() (Session, error) {
	select {
	case sess := <-l.sessions:
		return sess, nil
	case <-l.done:
		return nil, fmt.Errorf("transport: webrtc listener closed")
	}
}

func (l *webrtcListener) Endpoint() Endpoint { return l.endpoint }

func (l *webrtcListener) Close() error {
	l.closing.Do(func() {
		close(l.done)
		l.release()
	})
	return nil
}

// Dial reaches a peer by signaling rather than by connecting to an address.
//
// cfg.Address is the peer's agent id, which is what this transport's Listener
// advertised. The handshake runs over the tower, and if ICE succeeds the bytes flow
// peer-to-peer without touching it.
func (t *webrtcTransport) Dial(ctx context.Context, cfg DialConfig) (Session, error) {
	if cfg.Signaler == nil {
		return nil, fmt.Errorf("transport: webrtc needs a signaling channel to dial")
	}
	if cfg.Address == "" {
		return nil, errors.New("transport: webrtc needs a peer agent id to dial")
	}
	bind, err := parseICEBind(cfg.ICEBind)
	if err != nil {
		return nil, err
	}
	sessionID, err := newSessionID()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()

	pc, err := t.peerAPI(bind).NewPeerConnection(iceConfig(cfg.ICEServers))
	if err != nil {
		return nil, err
	}

	// The caller creates the data channel; the callee waits for it. Exactly one side
	// must, or both would open a channel the other ignores.
	dc, err := pc.CreateDataChannel("mole", nil)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	ch := make(chan *webrtc.DataChannel, 1)
	ch <- dc

	sess, err := negotiate(ctx, negotiation{
		pc:        pc,
		signaler:  cfg.Signaler,
		peer:      cfg.Address,
		sessionID: sessionID,
		channel:   ch,
	})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	return sess, nil
}

var (
	_ Transport = (*webrtcTransport)(nil)
	_ Listener  = (*webrtcListener)(nil)
)
