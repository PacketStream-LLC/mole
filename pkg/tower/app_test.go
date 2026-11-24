package tower

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestRPCWorkersRefuseWorkPastTheLimit(t *testing.T) {
	t.Parallel()
	workers := newRPCWorkers()
	release := make(chan struct{})
	for i := range maxConcurrentRPCPerConn {
		if !workers.tryGo(func() { <-release }) {
			t.Fatalf("worker %d refused below the limit", i)
		}
	}
	if workers.tryGo(func() {}) {
		t.Fatal("a worker past the limit was started")
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for !workers.tryGo(func() {}) {
		if time.Now().After(deadline) {
			t.Fatal("finished workers never released their slots")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSkipRequestLog(t *testing.T) {
	t.Parallel()
	app := fiber.New()
	wantSkipped := map[string]bool{
		"/health": true,
		"/":       false,
	}

	app.Use(func(c fiber.Ctx) error {
		if got := skipRequestLog(c); got != wantSkipped[c.Path()] {
			t.Fatalf("skipRequestLog(%q) = %v", c.Path(), got)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	for path := range wantSkipped {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response, err := app.Test(request)
		if err != nil {
			t.Fatalf("app.Test(%q): %v", path, err)
		}
		response.Body.Close()
	}
}
