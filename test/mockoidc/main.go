// Command mockoidc is a minimal OIDC issuer for exercising the oauth2 auth provider.
//
// It implements just enough of the spec for mole's provider to work end to end:
// discovery, a JWKS, an authorization endpoint that auto-approves, a token endpoint
// implementing authorization_code + PKCE and client_credentials, and userinfo.
//
// It is a TEST FIXTURE and is deliberately unsuitable for anything else: it approves
// every authorization request without authenticating a user, accepts any client id,
// and mints a fresh signing key on every start. Those are the properties that make it
// convenient for tests and unacceptable anywhere real, so it lives under test/ and is
// never linked into a production image.
//
// Usage:
//
//	mockoidc -listen :9000 -issuer http://localhost:9000
//
// Mint a token directly (handy for scripted tests, no browser needed):
//
//	curl -s -X POST http://localhost:9000/token \
//	  -d grant_type=client_credentials -d client_id=mole \
//	  -d 'sub=alice' -d 'scope=openid mole.use' | jq -r .access_token
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	josejwt "github.com/go-jose/go-jose/v4/jwt"
)

func main() {
	listen := flag.String("listen", envDefault("MOCKOIDC_LISTEN", ":9000"), "address to listen on")
	issuer := flag.String("issuer", envDefault("MOCKOIDC_ISSUER", ""), "issuer URL as clients will see it")
	audience := flag.String("audience", envDefault("MOCKOIDC_AUDIENCE", "mole"), "default aud claim")
	ttl := flag.Duration("ttl", 1*time.Hour, "access token lifetime")
	flag.Parse()

	if *issuer == "" {
		// The issuer must match what clients use, because the provider checks that
		// discovery and the iss claim agree with the configured issuer.
		*issuer = "http://localhost" + *listen
	}

	srv, err := newServer(*issuer, *audience, *ttl)
	if err != nil {
		log.Fatalf("mockoidc: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", srv.discovery)
	mux.HandleFunc("/jwks", srv.jwks)
	mux.HandleFunc("/authorize", srv.authorize)
	mux.HandleFunc("/token", srv.token)
	mux.HandleFunc("/userinfo", srv.userinfo)

	log.Printf("mockoidc: issuer=%s listening on %s", *issuer, *listen)
	server := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil {
		log.Fatalf("mockoidc: %v", err)
	}
}

type server struct {
	issuer   string
	audience string
	ttl      time.Duration

	key    *rsa.PrivateKey
	keyID  string
	signer jose.Signer

	mu    sync.Mutex
	codes map[string]pendingCode
}

// pendingCode is an issued authorization code awaiting redemption.
type pendingCode struct {
	subject   string
	scope     string
	challenge string
	claims    map[string]any
	expires   time.Time
}

func newServer(issuer, audience string, ttl time.Duration) (*server, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate signing key: %w", err)
	}
	keyID := randomString(8)

	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", keyID),
	)
	if err != nil {
		return nil, fmt.Errorf("build signer: %w", err)
	}

	return &server{
		issuer:   strings.TrimRight(issuer, "/"),
		audience: audience,
		ttl:      ttl,
		key:      key,
		keyID:    keyID,
		signer:   signer,
		codes:    map[string]pendingCode{},
	}, nil
}

func (s *server) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"issuer":                                s.issuer,
		"authorization_endpoint":                s.issuer + "/authorize",
		"token_endpoint":                        s.issuer + "/token",
		"userinfo_endpoint":                     s.issuer + "/userinfo",
		"jwks_uri":                              s.issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "client_credentials", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      []string{"openid", "profile", "offline_access"},
	})
}

func (s *server) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key:       s.key.Public(),
		KeyID:     s.keyID,
		Algorithm: string(jose.RS256),
		Use:       "sig",
	}}})
}

// authorize auto-approves and redirects with a code. The "user" is whatever the
// caller asks for via the sub parameter, defaulting to "alice": there is no login
// here, which is the main reason this is a fixture and not an identity provider.
func (s *server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirectURI := q.Get("redirect_uri")
	if redirectURI == "" {
		http.Error(w, "redirect_uri is required", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge") == "" {
		http.Error(w, "code_challenge is required (this fixture is PKCE-only)", http.StatusBadRequest)
		return
	}

	subject := valueOr(q.Get("sub"), "alice")
	code := randomString(16)

	s.mu.Lock()
	s.codes[code] = pendingCode{
		subject:   subject,
		scope:     valueOr(q.Get("scope"), "openid profile"),
		challenge: q.Get("code_challenge"),
		claims:    extraClaims(q),
		expires:   time.Now().Add(5 * time.Minute),
	}
	s.mu.Unlock()

	target, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	rq := target.Query()
	rq.Set("code", code)
	if state := q.Get("state"); state != "" {
		rq.Set("state", state)
	}
	target.RawQuery = rq.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (s *server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	switch r.Form.Get("grant_type") {
	case "authorization_code":
		s.tokenFromCode(w, r)
	case "client_credentials":
		// A direct mint, so tests can obtain a token without driving a browser.
		s.issueToken(w,
			valueOr(r.Form.Get("sub"), valueOr(r.Form.Get("client_id"), "service")),
			valueOr(r.Form.Get("scope"), "openid"),
			extraClaims(r.Form))
	default:
		writeError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (s *server) tokenFromCode(w http.ResponseWriter, r *http.Request) {
	code := r.Form.Get("code")

	s.mu.Lock()
	pending, ok := s.codes[code]
	// Codes are single-use: delete on redemption whether or not verification passes,
	// so a captured code cannot be retried.
	delete(s.codes, code)
	s.mu.Unlock()

	if !ok || time.Now().After(pending.expires) {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}

	verifier := r.Form.Get("code_verifier")
	if verifier == "" || pkceChallenge(verifier) != pending.challenge {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}

	s.issueToken(w, pending.subject, pending.scope, pending.claims)
}

func (s *server) issueToken(w http.ResponseWriter, subject, scope string, extra map[string]any) {
	now := time.Now()
	claims := map[string]any{
		"iss":   s.issuer,
		"sub":   subject,
		"aud":   s.audience,
		"iat":   now.Unix(),
		"nbf":   now.Unix(),
		"exp":   now.Add(s.ttl).Unix(),
		"scope": scope,
	}
	for k, v := range extra {
		claims[k] = v
	}

	raw, err := josejwt.Signed(s.signer).Claims(claims).Serialize()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error")
		return
	}
	writeJSON(w, map[string]any{
		"access_token": raw,
		"token_type":   "Bearer",
		"expires_in":   int(s.ttl.Seconds()),
		"scope":        scope,
	})
}

// userinfo echoes the claims of a presented token, so the provider's opaque-token
// mode can be exercised against the same fixture.
func (s *server) userinfo(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if raw == "" {
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	parsed, err := josejwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	var claims map[string]any
	if err := parsed.Claims(s.key.Public(), &claims); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	if exp, ok := claims["exp"].(float64); ok && time.Now().After(time.Unix(int64(exp), 0)) {
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	writeJSON(w, claims)
}

// extraClaims lifts claim_<name>=<value> parameters into token claims, so a test can
// exercise owner and admin claim mapping without the fixture knowing those names.
// A value of "true"/"false" becomes a bool, and a comma-separated value becomes a
// list, which covers how issuers usually publish roles.
func extraClaims(values url.Values) map[string]any {
	out := map[string]any{}
	for key, vals := range values {
		name, ok := strings.CutPrefix(key, "claim_")
		if !ok || len(vals) == 0 || name == "" {
			continue
		}
		v := vals[0]
		switch {
		case v == "true":
			out[name] = true
		case v == "false":
			out[name] = false
		case strings.Contains(v, ","):
			out[name] = strings.Split(v, ",")
		default:
			out[name] = v
		}
	}
	return out
}

func pkceChallenge(verifier string) string {
	sum := sha256Sum(verifier)
	return base64.RawURLEncoding.EncodeToString(sum)
}

func randomString(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("mockoidc: crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func valueOr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// sha256Sum is split out so the PKCE challenge computation reads clearly above.
func sha256Sum(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}
