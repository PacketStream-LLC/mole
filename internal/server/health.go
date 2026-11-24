package server

import (
	"net/http"
	"sync/atomic"
)

// healthPath is served on the websocket listener next to the data path.
const healthPath = "/health"

// health answers a supervisor's readiness probe.
//
// Ready means the tower can hand this server new work: registered, endpoints
// announced, and not draining. A rolling restart needs exactly that -- it must not take
// the next server down until the replacement is genuinely usable. A draining server is
// alive but not ready, so liveness must not be probed here: probe the port instead.
type health struct {
	ready atomic.Bool
}

func (h *health) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if !h.ready.Load() {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ready\n"))
}
