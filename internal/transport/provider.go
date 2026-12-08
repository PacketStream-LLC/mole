package transport

import (
	"fmt"
	"sort"
	"sync"
)

// Transport names. These are wire values carried in the broker offer and
// response. Each transport carries the same yamux session over a different wire.
const (
	// NameWebSocket works anywhere plain HTTP does. It needs a reachable port.
	NameWebSocket = "websocket"
	// NameTCP is raw yamux over a socket. It needs a directly reachable port and is
	// the most likely to be blocked by a middlebox.
	NameTCP = "tcp"
	// NameWebRTC needs no reachable port: peers meet through the tower's signaling
	// relay and ICE finds a path, or a TURN relay.
	NameWebRTC = "webrtc"
)

// preference orders transports best first by reachability, not wire cost: a
// tunnel that connects beats a faster one that might not. The tower intersects
// it with what both peers support.
var preference = []string{NameWebRTC, NameTCP, NameWebSocket}

var (
	registryMu sync.RWMutex
	registry   = map[string]Transport{}
)

// Register makes a transport available by name. Call it from a package init.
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
func Available() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()

	out := make([]string, 0, len(registry))
	for _, name := range preference {
		if _, ok := registry[name]; ok {
			out = append(out, name)
		}
	}
	// Unranked transports follow the ranked ones, so an out-of-tree transport
	// works without editing preference.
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
