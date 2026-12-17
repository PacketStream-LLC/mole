package transport

// WebRTC tunnel transport. It carries the same yamux session as websocket and
// tcp but needs no reachable port and no PublicIP: ICE negotiates the path and
// STUN discovers the address. Its advertised Address is the agent's own id,
// reached by signaling through the tower.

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

// defaultSTUN is used when no ICE server is configured. STUN only reveals the
// agent's reflexive address; no tunnel bytes pass through it.
var defaultSTUN = []string{"stun:stun.l.google.com:19302"}

// handshakeTimeout bounds ICE negotiation. Waiting longer mostly delays the
// fallback to another transport.
const handshakeTimeout = 20 * time.Second

// signalKind is a handshake message kind. Both sides trade SDP once, then
// stream candidates until connected.
type signalKind string

const (
	signalOffer     signalKind = "offer"
	signalAnswer    signalKind = "answer"
	signalCandidate signalKind = "candidate"
)

// webrtcSignal is this transport's wire format, carried opaquely by the tower.
type webrtcSignal struct {
	Kind signalKind `json:"kind"`
	// Session is the id the caller chose for this handshake. The callee echoes it,
	// which keeps concurrent handshakes between the same pair apart.
	Session   string                   `json:"session"`
	SDP       string                   `json:"sdp,omitempty"`
	Candidate *webrtc.ICECandidateInit `json:"candidate,omitempty"`
}

type webrtcTransport struct {
	mu sync.Mutex
	// apis holds one pion API per ICE bind set, keyed by iceBind.key.
	apis map[string]*webrtc.API
}

func (t *webrtcTransport) Name() string { return NameWebRTC }

// peerAPI returns the pion API for an ICE bind set. Data channels are detached
// so yamux can use them as an io.ReadWriteCloser. Detaching and the bind set
// are both API-wide settings, hence one API per set.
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

// Listen starts answering WebRTC offers from the signaling channel. There is
// nothing to bind: ICE allocates its own sockets per connection.
func (t *webrtcTransport) Listen(cfg ListenConfig) (Listener, error) {
	if cfg.Signaler == nil {
		return nil, fmt.Errorf("transport: webrtc needs a signaling channel to accept connections")
	}
	// Resolve every bind set first, so a bad address fails at startup.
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

	// Subscribe without a session: offers arrive before any session exists here.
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
			Address:   cfg.Signaler.AgentID(),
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

// acceptOffers answers each offer on its own goroutine, so a slow handshake
// does not block the next peer.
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
				// Candidates arrive on their handshake's own session subscription.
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

// answer runs the callee half of a handshake and queues the resulting Session.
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

	// Only the caller creates the data channels.
	ch := make(chan *webrtc.DataChannel, 1)
	mux := newDatagramMux(pc)
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() == datagramChannel {
			mux.accept(dc)
			return
		}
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

	sess = &webrtcSession{Session: sess, datagrams: mux}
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

// Dial reaches a peer by signaling. cfg.Address is the peer's agent id.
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

	// Only the caller creates the data channel; the callee waits for it.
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
	return &webrtcSession{Session: sess, datagrams: newDatagramMux(pc)}, nil
}

var (
	_ Transport = (*webrtcTransport)(nil)
	_ Listener  = (*webrtcListener)(nil)
)
