package oidc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Config describes the OAuth2 client used for login. ClientID and Issuer are
// typically set at build time. Scopes default to a minimal OIDC set when empty.
type Config struct {
	Issuer   string
	ClientID string
	Scopes   []string

	// ClientSecret, when set, makes this a confidential client: the token
	// endpoint is called with client authentication. Public clients leave it
	// empty and rely on PKCE. A shipped binary must never carry one; it belongs
	// only to a server that keeps it out of reach of end users.
	ClientSecret string
	AuthStyle    oauth2.AuthStyle

	// HTTPClient optionally overrides the client used for discovery and token
	// exchange. Nil uses a default client with a timeout.
	HTTPClient *http.Client

	// CallbackPage renders the page the browser lands on when the loopback redirect
	// returns, so a build can show its own. Nil shows a plain message.
	CallbackPage func(CallbackResult) []byte

	// Paste, when set, reads one line the user pastes while the browser flow waits,
	// for when the browser runs on another machine and its redirect to this one's
	// loopback never arrives: the user pastes the address it ended on, or the code.
	// It must return once ctx ends. Nil waits for the redirect alone.
	Paste func(ctx context.Context) (string, error)
}

// CallbackResult is how the browser sign-in ended, for CallbackPage.
type CallbackResult struct {
	// OK reports that the sign-in succeeded; Message says so, or why not, in a
	// sentence fit to show the user.
	OK      bool
	Message string
}

func (c Config) scopes() []string {
	if len(c.Scopes) > 0 {
		return c.Scopes
	}
	return []string{"openid", "profile", "offline_access"}
}

// Login runs an interactive OAuth2 login and returns the resulting token. When
// device is true it uses the Device Authorization Grant (headless-friendly);
// otherwise it uses the Authorization Code + PKCE loopback flow.
func (c Config) Login(ctx context.Context, device bool) (*oauth2.Token, error) {
	if device {
		return c.LoginDevice(ctx)
	}
	return c.LoginBrowser(ctx)
}

// LoginBrowser runs the Authorization Code + PKCE flow using a loopback
// redirect. It discovers endpoints from the issuer, opens the system browser to
// the discovered authorization endpoint, captures the redirect on an ephemeral
// localhost listener, and exchanges the code for a token at the discovered
// token endpoint. It never contacts a hardcoded URL.
func (c Config) LoginBrowser(ctx context.Context) (*oauth2.Token, error) {
	httpClient := httpClientWithTimeout(c.HTTPClient)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient)

	disc, err := Discover(ctx, httpClient, c.Issuer)
	if err != nil {
		return nil, err
	}
	if disc.AuthorizationEndpoint == "" {
		return nil, fmt.Errorf("oidc: issuer does not support the authorization code flow")
	}

	// Loopback listener on an ephemeral port; the redirect URI is derived from
	// the address the OS assigns.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("oidc: open loopback listener: %w", err)
	}
	defer ln.Close()
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port)

	conf := &oauth2.Config{
		ClientID:    c.ClientID,
		Endpoint:    disc.Endpoint(),
		RedirectURL: redirectURI,
		Scopes:      c.scopes(),
	}

	state, err := randomString(24)
	if err != nil {
		return nil, err
	}
	verifier := oauth2.GenerateVerifier()

	authURL := conf.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.S256ChallengeOption(verifier),
	)

	type result struct {
		code string
		err  error
	}
	resultCh := make(chan result, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errStr := q.Get("error"); errStr != "" {
			c.writeCallbackPage(w, false, "Login failed. You can close this window.")
			resultCh <- result{err: fmt.Errorf("oidc: authorization error: %s %s", errStr, q.Get("error_description"))}
			return
		}
		if q.Get("state") != state {
			c.writeCallbackPage(w, false, "Login failed (state mismatch). You can close this window.")
			resultCh <- result{err: fmt.Errorf("oidc: state mismatch")}
			return
		}
		code := q.Get("code")
		if code == "" {
			c.writeCallbackPage(w, false, "Login failed (no code). You can close this window.")
			resultCh <- result{err: fmt.Errorf("oidc: missing authorization code")}
			return
		}
		c.writeCallbackPage(w, true, "Login complete. You can close this window and return to the terminal.")
		resultCh <- result{code: code}
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	fmt.Fprintf(promptWriter, "Opening your browser to sign in.\nIf it does not open, visit:\n\n  %s\n\n", authURL)
	_ = openBrowser(authURL)

	if c.Paste != nil {
		fmt.Fprintf(promptWriter, "Signing in on another device? Paste the address the browser ends on (or its code) here:\n")
		pasteCtx, stopPaste := context.WithCancel(ctx)
		defer stopPaste()
		go func() {
			for {
				line, err := c.Paste(pasteCtx)
				if err != nil {
					return
				}
				code, perr := pastedCode(line, state)
				if perr != nil {
					fmt.Fprintf(promptWriter, "%v; paste it again:\n", perr)
					continue
				}
				if code == "" {
					continue
				}
				select {
				case resultCh <- result{code: code}:
				default:
				}
				return
			}
		}()
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-resultCh:
		if res.err != nil {
			return nil, res.err
		}
		tok, err := conf.Exchange(ctx, res.code, oauth2.VerifierOption(verifier))
		if err != nil {
			return nil, fmt.Errorf("oidc: exchange code: %w", err)
		}
		return tok, nil
	}
}

// LoginDevice runs the OAuth2 Device Authorization Grant, suitable for headless
// hosts. It discovers the device and token endpoints from the issuer, prompts
// the user with the verification URL and code, and polls until authorized.
func (c Config) LoginDevice(ctx context.Context) (*oauth2.Token, error) {
	httpClient := httpClientWithTimeout(c.HTTPClient)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient)

	disc, err := Discover(ctx, httpClient, c.Issuer)
	if err != nil {
		return nil, err
	}
	if disc.DeviceAuthorizationEndpoint == "" {
		return nil, fmt.Errorf("oidc: issuer does not support the device authorization grant")
	}

	conf := &oauth2.Config{
		ClientID: c.ClientID,
		Endpoint: disc.Endpoint(),
		Scopes:   c.scopes(),
	}

	da, err := conf.DeviceAuth(ctx)
	if err != nil {
		return nil, fmt.Errorf("oidc: device authorization: %w", err)
	}

	if da.VerificationURIComplete != "" {
		fmt.Fprintf(promptWriter, "To sign in, visit:\n\n  %s\n\n", da.VerificationURIComplete)
	} else {
		fmt.Fprintf(promptWriter, "To sign in, visit:\n\n  %s\n\nand enter the code: %s\n\n", da.VerificationURI, da.UserCode)
	}

	tok, err := conf.DeviceAccessToken(ctx, da)
	if err != nil {
		return nil, fmt.Errorf("oidc: device token: %w", err)
	}
	return tok, nil
}

// pastedCode takes the authorization code from what the user pasted: the redirect
// address (or just its query), or the bare code. A pasted state must match; a bare
// code carries none, which is safe because PKCE binds the code to this login.
func pastedCode(line, state string) (string, error) {
	line = strings.TrimSpace(line)
	if line == "" || !strings.Contains(line, "=") {
		return line, nil
	}
	query := line
	if i := strings.IndexByte(line, '?'); i >= 0 {
		query = line[i+1:]
	}
	if i := strings.IndexByte(query, '#'); i >= 0 {
		query = query[:i]
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return "", fmt.Errorf("that is not a sign-in address")
	}
	if e := q.Get("error"); e != "" {
		return "", fmt.Errorf("sign-in failed: %s %s", e, q.Get("error_description"))
	}
	if s := q.Get("state"); s != "" && s != state {
		return "", fmt.Errorf("that address is from another sign-in")
	}
	if q.Get("code") == "" {
		return "", fmt.Errorf("that address has no code")
	}
	return q.Get("code"), nil
}

// randomString returns a URL-safe random string of n bytes of entropy.
func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// writeCallbackPage answers the loopback redirect with CallbackPage, or a plain
// message without one.
func (c Config) writeCallbackPage(w http.ResponseWriter, ok bool, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if c.CallbackPage != nil {
		_, _ = w.Write(c.CallbackPage(CallbackResult{OK: ok, Message: msg}))
		return
	}
	fmt.Fprintf(w, "<!doctype html><html><body style=\"font-family:sans-serif\"><p>%s</p></body></html>", html.EscapeString(msg))
}

// openBrowser attempts to open url in the system browser. A failure is
// non-fatal; the URL is always printed so the user can open it manually.
var openBrowser = func(url string) error {
	var cmd string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
	case "windows":
		cmd, args = "rundll32", []string{"url.dll,FileProtocolHandler"}
	default:
		cmd = "xdg-open"
	}
	args = append(args, url)
	return exec.Command(cmd, args...).Start()
}
