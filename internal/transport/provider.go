package transport

import (
	"fmt"
	"sort"
	"sync"
)

// Transport names. These strings are wire values: they travel in the broker
// offer/response, so both peers resolve the same implementation.
// These are peers, not a primary plus escape hatches. Each carries the same yamux
// session over a different wire, and nothing above this package can tell which one a
// tunnel is running on. They differ only in what they require of the network.
const (
	// NameWebSocket is the universal baseline: it works anywhere plain HTTP does, so
	// reverse proxies, corporate egress filters and PaaS ingress all pass it. It needs
	// a reachable port, and pays an HTTP upgrade plus per-frame headers and
	// client->server masking for that reach.
	NameWebSocket = "websocket"
	// NameTCP is the leanest wire: a raw socket carrying yamux with no framing on top,
	// so no handshake and no per-message overhead. It needs a directly reachable port
	// and is the one most likely to be blocked by a filtering middlebox.
	NameTCP = "tcp"
	// NameWebRTC needs no reachable port at all: ICE allocates its own sockets and the
	// peers find each other through the tower's signaling relay, hole punching to a
	// direct path (or a TURN relay when that fails). It carries SCTP over mandatory
	// DTLS, so it trades CPU for connecting where the others cannot.
	NameWebRTC = "webrtc"
)

// preference orders transports best-first, by REACHABILITY rather than by wire cost.
//
// WebRTC leads because it needs no published port and negotiates its own path, so it
// succeeds in the widest range of networks; TCP is the leanest wire but the most
// easily blocked; websocket is last because its value is being universally allowed,
// which only matters once the others have failed.
//
// This is deliberately not a throughput ranking. A tunnel that connects is worth more
// than one that would have been marginally faster, and picking the cheapest wire first
// would mean routinely trying a port that is not reachable.
//
// The tower intersects this with what both peers report supporting, so adding a
// transport does not require every agent to understand it.
var preference = []string{NameWebRTC, NameTCP, NameWebSocket}

var (
	registryMu sync.RWMutex
	registry   = map[string]Transport{}
)

// Register makes a transport available by name. It is intended to be called from a
// package init so that linking an implementation is what enables it, mirroring how
// auth providers are registered.
func Register(t Transport) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[t.Name()]; dup {
		panic(fmt.Sprintf("transport: %q registered twice", t.Name()))
	}
	registry[t.Name()] = t
}

// Get returns a registered transport by name.
func Get(name string) (Transport, error) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	t, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("transport: %q is not available in this build", name)
	}
	return t, nil
}

// Available lists every registered transport in preference order.
//
// Every transport is compiled in, so this is the full set. Whether a given agent
// USES one is a runtime decision (see Enabled), not a build-time one: which
// transports a binary can speak should not depend on how it was compiled.
func Available() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()

	out := make([]string, 0, len(registry))
	for _, name := range preference {
		if _, ok := registry[name]; ok {
			out = append(out, name)
		}
	}
	// Anything registered but not ranked still gets reported, after the ranked set,
	// so an out-of-tree transport is usable without editing preference.
	unranked := make([]string, 0)
	for name := range registry {
		if !inPreference(name) {
			unranked = append(unranked, name)
		}
	}
	sort.Strings(unranked)
	return append(out, unranked...)
}

func inPreference(name string) bool {
	for _, p := range preference {
		if p == name {
			return true
		}
	}
	return false
}
