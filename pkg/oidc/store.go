package oidc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/oauth2"
)

// promptWriter is where interactive login prompts (URLs, codes) are written. It
// defaults to stderr so token output on stdout stays clean; tests may override.
var promptWriter io.Writer = os.Stderr

// Store persists an OAuth2 token to a file with owner-only permissions and
// yields a refreshing TokenSource that auto-renews via the discovered token
// endpoint, writing refreshed tokens back to disk.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore returns a Store backed by the given file path.
func NewStore(path string) *Store { return &Store{path: path} }

// DefaultCredentialsPath returns the conventional credentials location for the
// given app name, e.g. ~/.config/<app>/credentials.json, honoring
// XDG_CONFIG_HOME when set.
func DefaultCredentialsPath(app string) (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, app, "credentials.json"), nil
}

// Save writes tok to the store path (0600), creating parent dirs as needed.
func (s *Store) Save(tok *oauth2.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(tok)
}

func (s *Store) saveLocked(tok *oauth2.Token) error {
	if s.path == "" {
		return fmt.Errorf("oidc: credentials path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("oidc: create credentials dir: %w", err)
	}
	data, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("oidc: write credentials: %w", err)
	}
	return nil
}

// Load reads the stored token. A missing file returns (nil, nil).
func (s *Store) Load() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *Store) loadLocked() (*oauth2.Token, error) {
	if s.path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("oidc: read credentials: %w", err)
	}
	var tok oauth2.Token
	if err := json.Unmarshal(data, &tok); err != nil {
		return nil, fmt.Errorf("oidc: parse credentials: %w", err)
	}
	return &tok, nil
}

// Clear removes the stored credentials, if any.
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return nil
	}
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("oidc: remove credentials: %w", err)
	}
	return nil
}

// TokenSource returns an oauth2.TokenSource that reads the stored token and
// refreshes it against the issuer's discovered token endpoint. Refreshed tokens
// are persisted back to the store. It returns an error if no token is stored.
func (c Config) TokenSource(ctx context.Context, store *Store) (oauth2.TokenSource, error) {
	tok, err := store.Load()
	if err != nil {
		return nil, err
	}
	if tok == nil {
		return nil, fmt.Errorf("oidc: not logged in (no stored credentials)")
	}

	src, err := c.RefreshSource(ctx, tok)
	if err != nil {
		return nil, err
	}
	return &persistingTokenSource{src: src, store: store}, nil
}

// RefreshSource returns a TokenSource that hands out tok while it is valid and
// refreshes it against the issuer's discovered token endpoint as a public client once
// it expires. The caller persists refreshed tokens if it needs to.
func (c Config) RefreshSource(ctx context.Context, tok *oauth2.Token) (oauth2.TokenSource, error) {
	httpClient := httpClientWithTimeout(c.HTTPClient)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient)

	disc, err := Discover(ctx, httpClient, c.Issuer)
	if err != nil {
		return nil, err
	}
	conf := &oauth2.Config{
		ClientID: c.ClientID,
		Endpoint: disc.Endpoint(),
		Scopes:   c.scopes(),
	}
	return oauth2.ReuseTokenSource(tok, conf.TokenSource(ctx, tok)), nil
}

// persistingTokenSource wraps a TokenSource and writes any changed token back
// to the Store, so a refreshed access/refresh token survives process restarts.
type persistingTokenSource struct {
	src   oauth2.TokenSource
	store *Store
	mu    sync.Mutex
	last  string
}

func (p *persistingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := p.src.Token()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if tok.AccessToken != p.last {
		if err := p.store.Save(tok); err != nil {
			return nil, err
		}
		p.last = tok.AccessToken
	}
	return tok, nil
}
