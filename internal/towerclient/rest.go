// Package towerclient provides client helpers for talking to the mole tower:
// the REST registration endpoints and the per-agent RPC websocket channel.
// Clients, servers and the public SDK all build on it.
package towerclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/PacketStream-LLC/mole/pkg/auth"
)

// StatusError is a non-2xx response from the tower.
//
// It carries the status code because some of them are ACTIONABLE rather than merely
// failures: a 404 on registration means the id a client presented is not one the tower
// will honour, and the recovery is to ask for a new one. Matching on message text would
// couple that decision to wording nobody thinks of as an interface.
type StatusError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("tower %s %s: status %d: %s", e.Method, e.Path, e.Status, e.Body)
}

// NotFound reports whether err is a 404 from the tower.
func NotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}

// REST is a thin client for the tower's HTTP control plane.
type REST struct {
	baseURL   string
	authorize auth.AuthorizeHook
	http      *http.Client
}

// NewREST creates a REST client. baseURL may use http(s) scheme. authorize is
// invoked for every request to attach credentials; a nil hook sends the request
// unauthenticated.
func NewREST(baseURL string, authorize auth.AuthorizeHook) *REST {
	return &REST{
		baseURL:   strings.TrimRight(baseURL, "/"),
		authorize: authorize,
		http:      http.DefaultClient,
	}
}

func (r *REST) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.baseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.authorize != nil {
		if err := r.authorize(ctx, req); err != nil {
			return fmt.Errorf("authorize %s %s: %w", method, path, err)
		}
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return &StatusError{
			Method: method,
			Path:   path,
			Status: resp.StatusCode,
			Body:   strings.TrimSpace(string(msg)),
		}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
