package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthReadinessFollowsServerState(t *testing.T) {
	var h health
	status := func() int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, healthPath, nil))
		return rec.Code
	}
	if got := status(); got != http.StatusServiceUnavailable {
		t.Fatalf("%s = %d, want 503 before the server has announced", healthPath, got)
	}
	h.ready.Store(true)
	if got := status(); got != http.StatusOK {
		t.Fatalf("%s = %d, want 200 once announced", healthPath, got)
	}
	h.ready.Store(false) // draining
	if got := status(); got != http.StatusServiceUnavailable {
		t.Fatalf("%s = %d, want 503 while draining", healthPath, got)
	}
}
