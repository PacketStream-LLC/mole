package oauth2

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/gofiber/fiber/v3"
)

// TestIsAdmin covers the claim shapes an issuer publishes roles in. A missing claim
// must never grant admin.
func TestIsAdmin(t *testing.T) {
	cases := []struct {
		name   string
		cfg    Config
		claims map[string]any
		want   bool
	}{
		{"no admin claim configured", Config{}, map[string]any{"is_admin": true}, false},
		{"bool true", Config{AdminClaim: "is_admin"}, map[string]any{"is_admin": true}, true},
		{"bool false", Config{AdminClaim: "is_admin"}, map[string]any{"is_admin": false}, false},
		{"claim absent", Config{AdminClaim: "is_admin"}, map[string]any{"sub": "u"}, false},
		{"string truthy", Config{AdminClaim: "is_admin"}, map[string]any{"is_admin": "yes"}, true},
		{"string false", Config{AdminClaim: "is_admin"}, map[string]any{"is_admin": "false"}, false},
		{"string empty", Config{AdminClaim: "is_admin"}, map[string]any{"is_admin": ""}, false},
		{
			"required value in list",
			Config{AdminClaim: "roles", AdminValue: "mole-admin"},
			map[string]any{"roles": []any{"user", "mole-admin"}},
			true,
		},
		{
			"required value missing from list",
			Config{AdminClaim: "roles", AdminValue: "mole-admin"},
			map[string]any{"roles": []any{"user"}},
			false,
		},
		{
			"required value in space-delimited string",
			Config{AdminClaim: "roles", AdminValue: "mole-admin"},
			map[string]any{"roles": "user mole-admin"},
			true,
		},
		{
			"required value not satisfied by a truthy claim",
			Config{AdminClaim: "roles", AdminValue: "mole-admin"},
			map[string]any{"roles": true},
			false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAdmin(tc.claims, tc.cfg); got != tc.want {
				t.Fatalf("isAdmin = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestResolverSetsAdminFromClaim verifies the whole path end to end: a token
// validated against the issuer's userinfo endpoint yields Principal.Admin when the
// configured admin claim is present, and does not when it is not.
//
// Opaque mode is used so the test needs no signing key: the same isAdmin call runs
// for JWT validation.
func TestResolverSetsAdminFromClaim(t *testing.T) {
	claims := map[string]map[string]any{
		"admin-token": {
			"sub":                "svc",
			"org_id":             "team-a",
			"roles":              []string{"mole-admin"},
			"name":               "  Alice Example  ",
			"preferred_username": "  alice  ",
			"email":              "  alice@example.com  ",
			"picture":            "  https://example.com/alice.png  ",
		},
		"user-token": {"sub": "alice", "org_id": "team-a", "roles": []string{"member"}},
	}

	var issuer string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":            issuer,
			"userinfo_endpoint": issuer + "/userinfo",
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		token := auth.BearerToken(r.Header.Get("Authorization"))
		cl, ok := claims[token]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, cl)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	issuer = srv.URL

	resolver, err := NewResolver(Config{
		Issuer:     issuer,
		Opaque:     true,
		OwnerClaim: "org_id",
		AdminClaim: "roles",
		AdminValue: "mole-admin",
	})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}

	adminPrincipal := mustResolve(t, resolver, "admin-token")
	if !adminPrincipal.Admin {
		t.Fatal("a token carrying the admin role did not resolve to an admin principal")
	}
	if adminPrincipal.OwnerID != "team-a" {
		t.Fatalf("owner = %q, want team-a", adminPrincipal.OwnerID)
	}
	wantProfile := auth.Profile{
		DisplayName: "Alice Example",
		Username:    "alice",
		Email:       "alice@example.com",
		PictureURL:  "https://example.com/alice.png",
	}
	if adminPrincipal.Profile != wantProfile {
		t.Fatalf("profile = %+v, want %+v", adminPrincipal.Profile, wantProfile)
	}
	if adminPrincipal.Claims["name"] != "  Alice Example  " {
		t.Fatalf("raw name claim = %q, want whitespace preserved", adminPrincipal.Claims["name"])
	}

	userPrincipal := mustResolve(t, resolver, "user-token")
	if userPrincipal.Admin {
		t.Fatal("a token without the admin role must not be admin")
	}
	if userPrincipal.Profile != (auth.Profile{}) {
		t.Fatalf("profile without standard claims = %+v, want empty", userPrincipal.Profile)
	}

	if _, err := runResolver(t, resolver, "forged-token"); err == nil {
		t.Fatal("a token the issuer rejected must be unauthenticated")
	}
	if _, err := runResolver(t, resolver, ""); err == nil {
		t.Fatal("a request with no token must be unauthenticated")
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func runResolver(t *testing.T, r auth.Resolver, token string) (auth.Principal, error) {
	t.Helper()
	app := fiber.New()
	var (
		p      auth.Principal
		resErr error
	)
	app.Get("/", func(c fiber.Ctx) error {
		p, resErr = r(c)
		return c.SendStatus(200)
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if _, err := app.Test(req); err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	return p, resErr
}

func mustResolve(t *testing.T, r auth.Resolver, token string) auth.Principal {
	t.Helper()
	p, err := runResolver(t, r, token)
	if err != nil {
		t.Fatalf("resolve %s: %v", token, err)
	}
	return p
}
