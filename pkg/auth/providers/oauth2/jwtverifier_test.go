package oauth2

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// signedToken signs claims with key the way an issuer does.
func signedToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.PS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func keySetHandler(key *rsa.PrivateKey, hits *atomic.Int32) http.HandlerFunc {
	jwk := jose.JSONWebKey{Key: &key.PublicKey, KeyID: "k1", Algorithm: string(jose.PS256), Use: "sig"}
	return func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{jwk}})
	}
}

// JWKSURL replaces the jwks_uri the discovery document names: keys come from the
// override, and the discovered location is never fetched.
func TestJWTVerifierFetchesKeysFromJWKSURLOverride(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var discoveredHits, overrideHits atomic.Int32

	var issuer string
	issuerMux := http.NewServeMux()
	issuerMux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/jwks"})
	})
	issuerMux.HandleFunc("/jwks", keySetHandler(key, &discoveredHits))
	issuerSrv := httptest.NewServer(issuerMux)
	t.Cleanup(issuerSrv.Close)
	issuer = issuerSrv.URL

	overrideSrv := httptest.NewServer(keySetHandler(key, &overrideHits))
	t.Cleanup(overrideSrv.Close)

	v, err := NewJWTVerifier(Config{Issuer: issuer, Audience: "tower", JWKSURL: overrideSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	token := signedToken(t, key, map[string]any{
		"iss": issuer, "aud": "tower", "sub": "s", "exp": time.Now().Add(time.Hour).Unix(),
	})
	if _, err := v.Verify(context.Background(), token); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if overrideHits.Load() == 0 {
		t.Fatal("keys were not fetched from the JWKS URL override")
	}
	if discoveredHits.Load() != 0 {
		t.Fatal("the discovered jwks_uri was fetched despite the override")
	}
}

// VerifyIssued checks everything Verify does except the audience.
func TestJWTVerifierVerifyIssuedSkipsOnlyAudience(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	keys := httptest.NewServer(keySetHandler(key, &hits))
	t.Cleanup(keys.Close)
	const issuer = "https://issuer.example"

	v, err := NewJWTVerifier(Config{Issuer: issuer, Audience: "tower", JWKSURL: keys.URL})
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour).Unix()
	otherAudience := signedToken(t, key, map[string]any{"iss": issuer, "aud": "mole-client", "sub": "u", "exp": exp})
	if _, err := v.VerifyIssued(context.Background(), otherAudience); err != nil {
		t.Fatalf("VerifyIssued rejected a token for another audience: %v", err)
	}
	if _, err := v.Verify(context.Background(), otherAudience); err == nil {
		t.Fatal("Verify accepted a token for another audience")
	}

	otherIssuer := signedToken(t, key, map[string]any{"iss": "https://other.example", "aud": "tower", "sub": "u", "exp": exp})
	if _, err := v.VerifyIssued(context.Background(), otherIssuer); err == nil {
		t.Fatal("VerifyIssued accepted a token from another issuer")
	}
	expired := signedToken(t, key, map[string]any{"iss": issuer, "aud": "tower", "sub": "u", "exp": time.Now().Add(-time.Hour).Unix()})
	if _, err := v.VerifyIssued(context.Background(), expired); err == nil {
		t.Fatal("VerifyIssued accepted an expired token")
	}
}
