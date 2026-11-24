package e2e

// The OpenAPI document must describe every route the tower serves.
//
// The UI generates its API client from this document, so a route missing from it is a
// route the console cannot call -- and nothing else catches that. It does not fail a
// build, it does not fail a handler test; the endpoint simply is not in the generated
// types, and the feature looks unimplemented.
//
// That is exactly what happened: the live app and the document were built from two
// separate lists of route groups, and tunnel and token management were registered on one
// but not the other.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// openAPIPaths returns the path -> methods map from a document.
func openAPIPaths(t *testing.T, doc []byte) map[string]map[string]any {
	t.Helper()
	var parsed struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatalf("parse OpenAPI document: %v", err)
	}
	if len(parsed.Paths) == 0 {
		t.Fatal("the OpenAPI document describes no paths at all")
	}
	return parsed.Paths
}

// Every route group the tower serves must appear in the document it publishes.
//
// The list is explicit rather than derived: deriving it from the same registration
// function the document uses would make the test pass by construction, which is the
// tautology that let this break in the first place.
func TestOpenAPIDescribesEveryRouteGroup(t *testing.T) {
	t.Parallel()
	doc, err := tower.OpenAPI()
	if err != nil {
		t.Fatalf("OpenAPI: %v", err)
	}
	paths := openAPIPaths(t, doc)

	want := map[string][]string{
		"/v1/auth/methods":        {"get"},
		"/v1/client-auth/methods": {"get"},
		"/v1/auth/signin":         {"post"},
		"/v1/auth/signout":        {"post"},
		"/v1/clients":             {"get", "post"},
		"/v1/clients/{id}":        {"delete"},
		"/v1/info":                {"get"},
		"/v1/servers":             {"get", "post"},
		"/v1/servers/{id}":        {"delete"},
		"/v1/tokens":              {"get", "post"},
		"/v1/tokens/{id}":         {"delete"},
		"/v1/tunnels":             {"get", "post"},
		"/v1/tunnels/{id}":        {"delete", "get", "patch"},
		"/v1/users":               {"get", "post"},
		"/v1/users/{id}":          {"delete"},
		"/v1/servers/discover":    {"get"},
	}

	for path, methods := range want {
		ops, ok := paths[path]
		if !ok {
			t.Errorf("the document omits %s entirely; a route the console cannot call", path)
			continue
		}
		for _, m := range methods {
			if _, ok := ops[m]; !ok {
				t.Errorf("the document omits %s %s", m, path)
			}
		}
	}
}

// The document a RUNNING tower serves must match the one the generator dumps, or the
// UI's types describe a different API than the one answering its requests.
func TestServedOpenAPIMatchesTheDump(t *testing.T) {
	t.Parallel()
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: "test-token"})

	resp, err := http.Get(towerURL + "/openapi.json")
	if err != nil {
		t.Fatalf("GET /openapi.json: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /openapi.json: status %d", resp.StatusCode)
	}

	var served struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&served); err != nil {
		t.Fatalf("decode served document: %v", err)
	}

	dumped, err := tower.OpenAPI()
	if err != nil {
		t.Fatalf("OpenAPI: %v", err)
	}
	dumpedPaths := openAPIPaths(t, dumped)

	for path, ops := range dumpedPaths {
		servedOps, ok := served.Paths[path]
		if !ok {
			t.Errorf("the running tower does not serve %s, but the dump describes it", path)
			continue
		}
		for m := range ops {
			if _, ok := servedOps[m]; !ok {
				t.Errorf("the running tower does not serve %s %s", m, path)
			}
		}
	}
	for path := range served.Paths {
		if _, ok := dumpedPaths[path]; !ok {
			t.Errorf("the running tower serves %s, but the dump omits it: the generated "+
				"client would have no way to call it", path)
		}
	}
}
