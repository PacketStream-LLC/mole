package e2e

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower/webui"
)

// get performs a GET against the tower and returns status, body and headers.
func get(t *testing.T, url string) (int, string, http.Header) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, string(body), resp.Header
}

func TestPublicStatusEndpoints(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: "test-token"})

	for _, path := range []string{"/", "/health"} {
		status, body, headers := get(t, towerURL+path)
		if status != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want 200", path, status)
		}
		if strings.TrimSpace(body) != `{"status":"ok"}` {
			t.Fatalf("GET %s: body = %q, want status ok", path, body)
		}
		if contentType := headers.Get("Content-Type"); !strings.Contains(contentType, "application/json") {
			t.Fatalf("GET %s: content-type = %q, want application/json", path, contentType)
		}
	}
}

// TestUIDoesNotShadowAPI is the guarantee that matters regardless of build line:
// mounting the UI at the root must never change how the API answers. It runs both
// with and without the embedded UI, since the mount is what could break it.
func TestUIDoesNotShadowAPI(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	// An unauthenticated API call must still return the API's JSON error rather
	// than the SPA shell. Serving HTML here would turn a clear 401 into a JSON
	// parse error in every client.
	status, body, _ := get(t, towerURL+"/v1/tunnels")
	if status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/tunnels: status = %d, want 401", status)
	}
	if strings.Contains(body, "<!doctype html") || strings.Contains(body, "<html") {
		t.Fatalf("GET /v1/tunnels returned HTML instead of a JSON error: %s", body)
	}

	// An unknown path under the reserved API prefix must 404, not fall back to
	// the SPA shell.
	status, body, _ = get(t, towerURL+"/v1/does-not-exist")
	if status != http.StatusNotFound {
		t.Fatalf("GET /v1/does-not-exist: status = %d, want 404", status)
	}
	if strings.Contains(body, "<html") {
		t.Fatalf("unknown API path fell through to the UI shell: %s", body)
	}

	// The OpenAPI document is what the UI generates its types from, so it must
	// survive the UI mount.
	if status, _, _ := get(t, towerURL+"/openapi.json"); status != http.StatusOK {
		t.Fatalf("GET /openapi.json: status = %d, want 200", status)
	}
}

// TestUIServing covers the embedded-UI build: the shell is served under /ui and
// unknown UI paths fall back to it so client-side routes survive a full page load.
// It skips on the default build, which embeds no UI.
func TestUIServing(t *testing.T) {
	t.Parallel()
	if !webui.Enabled() {
		t.Skip("built without -tags embedui; no UI is embedded")
	}
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: "test-token"})

	status, body, hdr := get(t, towerURL+"/ui/")
	if status != http.StatusOK {
		t.Fatalf("GET /ui/: status = %d, want 200", status)
	}
	if !strings.Contains(strings.ToLower(body), "<html") {
		t.Fatalf("GET /ui/ did not return an HTML document: %s", body)
	}
	if ct := hdr.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("GET /ui/ content-type = %q, want text/html", ct)
	}

	// The root and /index.html serve the same shell as the fallback, so they need
	// the same revalidation. A long max-age here is the worst case: the shell
	// names content-hashed bundles, so a browser holding a stale copy after an
	// upgrade fetches assets that are gone and renders a blank console, and it is
	// the entry point every operator loads.
	for _, path := range []string{"/ui/", "/ui/index.html"} {
		_, _, h := get(t, towerURL+path)
		if cc := h.Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
			t.Fatalf("GET %s cache-control = %q, want no-cache", path, cc)
		}
	}

	// Hashed assets are immutable, so they must still cache hard; the fix above
	// must not have flattened caching for everything.
	assetPath := findAssetPath(t, body)
	_, _, assetHdr := get(t, towerURL+uiPath(assetPath))
	if cc := assetHdr.Get("Cache-Control"); !strings.Contains(cc, "max-age=") {
		t.Fatalf("GET %s cache-control = %q, want a max-age", assetPath, cc)
	}

	// A client-side route must resolve to the shell on a fresh load, otherwise
	// deep links and reloads 404.
	status, body, hdr = get(t, towerURL+"/ui/servers")
	if status != http.StatusOK {
		t.Fatalf("GET /ui/servers: status = %d, want 200 (SPA fallback)", status)
	}
	if !strings.Contains(strings.ToLower(body), "<html") {
		t.Fatalf("GET /ui/servers did not return the SPA shell: %s", body)
	}
	// The shell references content-hashed bundles, so caching it would serve
	// assets that no longer exist after a redeploy.
	if cc := hdr.Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("SPA shell cache-control = %q, want no-cache", cc)
	}

	// A missing asset must 404 rather than fall back to the shell. Serving HTML
	// for a missing script turns a broken deploy into a confusing parse error in
	// the browser instead of an obvious failed request.
	status, body, _ = get(t, towerURL+"/assets/does-not-exist.js")
	if status != http.StatusNotFound {
		t.Fatalf("GET a missing asset: status = %d, want 404", status)
	}
	if strings.Contains(strings.ToLower(body), "<html") {
		t.Fatalf("missing asset fell back to the SPA shell: %s", body)
	}
}

// findAssetPath pulls a hashed asset URL out of the shell so the caching
// assertions run against a real emitted filename rather than a guessed one.
func findAssetPath(t *testing.T, shell string) string {
	t.Helper()
	const prefix = "/assets/"
	i := strings.Index(shell, prefix)
	if i < 0 {
		t.Fatalf("shell references no %s asset: %s", prefix, shell)
	}
	rest := shell[i:]
	end := strings.IndexAny(rest, `"'`)
	if end < 0 {
		t.Fatalf("could not delimit asset URL in shell: %s", rest)
	}
	return rest[:end]
}

func uiPath(path string) string {
	return "/ui" + path
}

// TestUIDisabledWithoutTag asserts the default build stays API-only, so the tag
// genuinely gates the UI instead of it leaking into every binary.
func TestUIDisabledWithoutTag(t *testing.T) {
	t.Parallel()
	if webui.Enabled() {
		t.Skip("built with -tags embedui; the UI is expected to be served")
	}
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: "test-token"})

	if status, _, _ := get(t, towerURL+"/ui/"); status != http.StatusNotFound {
		t.Fatalf("GET /ui/ on an API-only tower: status = %d, want 404", status)
	}
}
