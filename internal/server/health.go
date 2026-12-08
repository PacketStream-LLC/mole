package server

import (
	"net/http"
	"sync/atomic"
)

// healthPath is served on the websocket listener next to the data path.
const healthPath = "/health"

// health answers a supervisor's readiness probe. Ready means registered, announced and
// not draining. A draining server is alive but not ready, so probe the port for liveness.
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
