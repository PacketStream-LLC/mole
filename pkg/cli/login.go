package cli

// Client sign-in.
//
// A client's credential IS its user identity: whoever is signed in owns the tunnels
// that client exports. The tower is asked how to authenticate (GET /v1/auth/methods)
// rather than assumed, so the same binary works against a password deployment and an
// OIDC one.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/oidc"
	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
	"golang.org/x/oauth2"
	"golang.org/x/term"
)

// sessionCredentials is a stored sign-in for one tower.
//
// An OAuth2 sign-in keeps what it needs to refresh on its own -- the refresh token and
// the public client and issuer it signed in with -- so a long-running daemon outlives
// its access token. Headers are the extra request inputs the tower asked for at
// sign-in (a project, for instance), sent with every request.
type sessionCredentials struct {
	TowerURL     string            `json:"tower_url"`
	Token        string            `json:"token"`
	Username     string            `json:"username,omitempty"`
	RefreshToken string            `json:"refresh_token,omitempty"`
	Expiry       time.Time         `json:"expiry,omitempty"`
	Issuer       string            `json:"issuer,omitempty"`
	ClientID     string            `json:"client_id,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
}

// sessionStore persists sessionCredentials next to the OIDC credential file, using
// the same 0600 discipline.
type sessionStore struct{ path string }

// sessionStorePath returns where the stored login lives.
func sessionStorePath() (string, error) {
	return oidc.DefaultCredentialsPath("mole")
}

func newSessionStore() (*sessionStore, error) {
	path, err := sessionStorePath()
	if err != nil {
		return nil, err
	}
	return &sessionStore{path: filepath.Join(filepath.Dir(path), "session.json")}, nil
}

func (s *sessionStore) load() (*sessionCredentials, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	var creds sessionCredentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, fmt.Errorf("parse credentials: %w", err)
	}
	return &creds, nil
}

func (s *sessionStore) save(creds sessionCredentials) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create credentials dir: %w", err)
	}
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("write credentials: %w", err)
	}
	return nil
}

// lock serializes refreshing across mole processes sharing this login -- a daemon and
// the commands run beside it. The issuer rotates the refresh token on every refresh, so
// two processes refreshing from the same one would present a spent token, which an
// issuer takes as theft and answers by revoking the whole login.
//
// It is an O_EXCL lock file rather than flock so it works the same on Windows. A lock
// older than any refresh takes was left by a process that died holding it.
func (s *sessionStore) lock() (func(), error) {
	path := s.path + ".lock"
	deadline := time.Now().Add(15 * time.Second)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("lock credentials: %w", err)
		}
		if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) > 30*time.Second {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another mole process is still refreshing the login (remove %s if none is)", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *sessionStore) clear() error {
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove credentials: %w", err)
	}
	return nil
}

// session is a stored login in use. It authorizes each request with a current access
// token, refreshing and re-saving it once it expires.
type session struct {
	store *sessionStore
	mu    sync.Mutex
	creds sessionCredentials
}

// loadSession returns the stored login for towerURL, or nil. A login for a different
// tower is ignored rather than sent somewhere it does not belong.
func loadSession(towerURL string) *session {
	store, err := newSessionStore()
	if err != nil {
		return nil
	}
	creds, err := store.load()
	if err != nil || creds == nil || creds.Token == "" || !sameTower(creds.TowerURL, towerURL) {
		return nil
	}
	return &session{store: store, creds: *creds}
}

func (s *session) authorize(_ context.Context, req *http.Request) error {
	token, err := s.token()
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	for name, value := range s.headers() {
		req.Header.Set(name, value)
	}
	return nil
}

func (s *session) headers() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.creds.Headers
}

// token returns a current access token. A login with nothing to refresh with -- a
// password sign-in -- returns its token as stored.
func (s *session) token() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.creds.RefreshToken == "" || s.creds.Issuer == "" || s.creds.ClientID == "" || fresh(s.creds) {
		return s.creds.Token, nil
	}

	unlock, err := s.store.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another process may have refreshed since this one loaded the login. Its refresh
	// token is the live one; presenting ours again would get the login revoked.
	if disk, err := s.store.load(); err == nil && disk != nil && disk.RefreshToken != "" &&
		sameTower(disk.TowerURL, s.creds.TowerURL) {
		s.creds = *disk
		if fresh(s.creds) {
			return s.creds.Token, nil
		}
	}

	c := s.creds
	src, err := oidc.Config{Issuer: c.Issuer, ClientID: c.ClientID}.RefreshSource(context.Background(), &oauth2.Token{
		AccessToken:  c.Token,
		TokenType:    "Bearer",
		RefreshToken: c.RefreshToken,
		Expiry:       c.Expiry,
	})
	if err != nil {
		return "", fmt.Errorf("refresh the stored login: %w", err)
	}
	tok, err := src.Token()
	if err != nil {
		return "", fmt.Errorf("refresh the stored login (run `login` again): %w", err)
	}
	s.creds.Token = tok.AccessToken
	s.creds.Expiry = tok.Expiry
	if tok.RefreshToken != "" {
		s.creds.RefreshToken = tok.RefreshToken
	}
	// Saved under the lock, so the next process starts from this refresh token. A
	// failed save still leaves this process working.
	_ = s.store.save(s.creds)
	return s.creds.Token, nil
}

// fresh reports whether a stored access token has life left in it. A token without an
// expiry never expires, as oauth2 treats it.
func fresh(c sessionCredentials) bool {
	return c.Expiry.IsZero() || time.Until(c.Expiry) > 30*time.Second
}

// storedSessionTower returns the tower a stored login is for, or empty.
//
// It exists because a login records which tower it signed in to, and that is the only
// record of it: nothing writes the URL into a config file. Without consulting it, a
// command that starts from the built-in default (127.0.0.1:8080) looks for a session
// belonging to a tower the user never signed in to, finds none, and reports being
// signed out while a perfectly good credential sits on disk.
func storedSessionTower() string {
	store, err := newSessionStore()
	if err != nil {
		return ""
	}
	creds, err := store.load()
	if err != nil || creds == nil || creds.Token == "" {
		return ""
	}
	return creds.TowerURL
}

// applyStoredTowerURL points cfg at the tower a stored login belongs to, unless the
// caller has said otherwise.
//
// Anything explicit wins: a --tower flag, a config file, or MOLE_TOWER_URL. Only the
// built-in default is replaced, because that default is a guess rather than a
// statement of intent -- and a signed-in user meant the tower they signed in to.
func applyStoredTowerURL(cfg *config.ClientConfig, explicit bool) {
	if explicit || cfg.TowerURL != config.DefaultClient().TowerURL {
		return
	}
	if url := storedSessionTower(); url != "" {
		cfg.TowerURL = url
	}
}

func sameTower(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

// resolveTowerURL loads the client config to find which tower to authenticate
// against, honouring --tower.
func resolveTowerURL(cfgPath, flagURL string) (string, error) {
	cfg := config.DefaultClient()
	if err := config.LoadRole(cfgPath, config.ClientConfigPaths(), &cfg); err != nil {
		return "", err
	}
	if flagURL != "" {
		cfg.TowerURL = flagURL
	}
	applyDefaultTowerURL(&cfg)
	if cfg.TowerURL == "" {
		return "", fmt.Errorf("no tower URL configured; pass --tower or set MOLE_TOWER_URL")
	}
	return cfg.TowerURL, nil
}

// readLoginPassword reads a password without echoing it. --password and
// MOLE_PASSWORD exist for scripted use; neither is preferred, since an argument is
// visible in the process list.
func readLoginPassword(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if env := os.Getenv("MOLE_PASSWORD"); env != "" {
		return env, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("no password supplied: use --password, MOLE_PASSWORD, or run interactively")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return string(pw), nil
}

func readUsername(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if env := os.Getenv("MOLE_USERNAME"); env != "" {
		return env, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("no username supplied: use --username or MOLE_USERNAME")
	}
	fmt.Fprint(os.Stderr, "Username: ")
	var name string
	if _, err := fmt.Scanln(&name); err != nil {
		return "", err
	}
	return strings.TrimSpace(name), nil
}

// pickMethod chooses the flow to run from what the tower advertises. Password wins
// when both are offered: it is the flow that needs no browser.
func pickMethod(methods []protocol.AuthMethod) (protocol.AuthMethod, error) {
	var oauth protocol.AuthMethod
	for _, m := range methods {
		switch m.Kind {
		case "password":
			return m, nil
		case "oauth2":
			if oauth.Kind == "" {
				oauth = m
			}
		}
	}
	if oauth.Kind != "" {
		return oauth, nil
	}
	return protocol.AuthMethod{}, fmt.Errorf("this tower issues no interactive credential; it accepts only pre-issued tokens (use --token or MOLE_TOKEN)")
}

// loginInputFlag gives a sign-in input its own flag on `mole login`. The core build
// knows no inputs -- the tower names them at sign-in -- but a distribution knows which
// its tower asks for and registers them in an init, so `--project ID` stands in for
// `--input project=ID`. See AddLoginInput.
type loginInputFlag struct {
	// flag is the flag's name, input the advertised input's name or header.
	flag, input, usage string
	// prompt, when set, is what the terminal says when it asks for the input.
	prompt string
}

// loginInputFlags are the flags this build adds to `mole login`.
var loginInputFlags []loginInputFlag

// loginCallbackPage is the page a distribution shows the browser when `mole login`
// returns from the issuer. Nil keeps the plain message.
var loginCallbackPage func(oidc.CallbackResult) []byte

// withInputFlags adds the values given through input flags to the --input ones.
func withInputFlags(inputs []string, flags []loginInputFlag, values []string) []string {
	for i, f := range flags {
		if values[i] != "" {
			inputs = append(inputs, f.input+"="+values[i])
		}
	}
	return inputs
}

func newLoginCmd() *cobra.Command {
	var (
		cfgPath     string
		towerURL    string
		username    string
		password    string
		device      bool
		inputs      []string
		inputFlags  = loginInputFlags
		inputValues = make([]string, len(inputFlags))
	)
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to the tower and store the credential",
		Long: "Sign in as a user. The resulting session is this client's credential and " +
			"determines who owns the tunnels it exports. The flow is chosen from what " +
			"the tower advertises for mole clients at /v1/client-auth/methods.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signalContext()
			defer cancel()

			url, err := resolveTowerURL(cfgPath, towerURL)
			if err != nil {
				return err
			}
			rest := towerclient.NewREST(url, nil)
			resp, err := rest.ClientAuthMethods(ctx)
			if err != nil {
				return fmt.Errorf("ask %s how to authenticate: %w", url, err)
			}
			method, err := pickMethod(resp.Methods)
			if err != nil {
				return err
			}
			method.RequestInputs = promptInputs(requireInputs(method.RequestInputs), inputFlags)
			given, err := parseInputs(method.RequestInputs, withInputFlags(inputs, inputFlags, inputValues))
			if err != nil {
				return err
			}

			var (
				creds sessionCredentials
				via   string
			)
			switch method.Kind {
			case "oauth2":
				creds, err = loginDiscoveredOIDC(ctx, url, method, device)
				via = "via " + method.Issuer
			default:
				creds, err = loginPassword(ctx, rest, url, username, password)
				via = "as " + creds.Username
			}
			if err != nil {
				return err
			}

			// The inputs are asked for once signed in, so the ones the tower can list
			// (the caller's projects, say) are offered as a selection.
			signedIn := towerclient.NewREST(url, auth.BearerAuthorizer(creds.Token))
			if creds.Headers, err = collectRequestInputs(ctx, signedIn, method.RequestInputs, given); err != nil {
				return err
			}
			store, err := newSessionStore()
			if err != nil {
				return err
			}
			if err := store.save(creds); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Signed in to %s %s.\n", url, via)
			for _, in := range method.RequestInputs {
				if v, ok := creds.Headers[in.Header]; ok {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", inputLabel(in), v)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&towerURL, "tower", "", "tower base URL")
	cmd.Flags().StringVar(&username, "username", "", "username (prompts when omitted)")
	cmd.Flags().StringVar(&password, "password", "", "password (prompts when omitted; prefer the prompt)")
	cmd.Flags().BoolVar(&device, "device", false, "use the device authorization flow (for headless hosts)")
	cmd.Flags().StringArrayVar(&inputs, "input", nil,
		"answer an input the tower asks for at sign-in, as NAME=VALUE where NAME is the input's name "+
			"or header (repeatable; e.g. --input project=ID). Inputs not given are offered on a terminal")
	for i, f := range inputFlags {
		cmd.Flags().StringVar(&inputValues[i], f.flag, "", f.usage)
	}
	return cmd
}

// requireInputs makes every sign-in input one this client must answer. A mole client
// acts for exactly one owner, so the empty answer a web UI may give (reading across
// every project, say) is not one it can sign in with. The tower already sends them
// so; this holds against a tower that does not yet.
func requireInputs(inputs []protocol.AuthRequestInput) []protocol.AuthRequestInput {
	out := make([]protocol.AuthRequestInput, 0, len(inputs))
	for _, in := range inputs {
		in.Required = true
		in.EmptyLabel = ""
		in.Description = ""
		out = append(out, in)
	}
	return out
}

// promptInputs gives an input the prompt its build registered for it.
func promptInputs(inputs []protocol.AuthRequestInput, flags []loginInputFlag) []protocol.AuthRequestInput {
	for i, in := range inputs {
		for _, f := range flags {
			if f.prompt != "" && (strings.EqualFold(f.input, in.Name) || strings.EqualFold(f.input, in.Header)) {
				inputs[i].Description = f.prompt
			}
		}
	}
	return inputs
}

// parseInputs reads --input NAME=VALUE, NAME being an advertised input's name or
// header, and returns the values keyed by header.
func parseInputs(advertised []protocol.AuthRequestInput, given []string) (map[string]string, error) {
	values := map[string]string{}
	for _, kv := range given {
		name, value, ok := strings.Cut(kv, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, fmt.Errorf("--input %q: want NAME=VALUE", kv)
		}
		in, ok := findInput(advertised, name)
		if !ok {
			var known []string
			for _, in := range advertised {
				known = append(known, inputName(in))
			}
			return nil, fmt.Errorf("the tower asks for no input %q (it asks for: %s)", name, strings.Join(known, ", "))
		}
		values[in.Header] = strings.TrimSpace(value)
	}
	return values, nil
}

func findInput(advertised []protocol.AuthRequestInput, name string) (protocol.AuthRequestInput, bool) {
	for _, in := range advertised {
		if strings.EqualFold(in.Name, name) || strings.EqualFold(in.Header, name) {
			return in, true
		}
	}
	return protocol.AuthRequestInput{}, false
}

// inputName is how --input refers to an input: its name, else its header.
func inputName(in protocol.AuthRequestInput) string {
	if in.Name != "" {
		return in.Name
	}
	return in.Header
}

func inputLabel(in protocol.AuthRequestInput) string {
	if in.Label != "" {
		return in.Label
	}
	return in.Header
}

// collectRequestInputs answers the extra inputs the tower asked for at sign-in, each
// sent as a header on every request afterwards: from --input, otherwise asked on a
// terminal -- as a selection when the tower can list the values (rest carries the
// new credential for that). The CLI attaches no meaning to them; what an input is
// for is the auth provider's business, described by the label it advertises.
func collectRequestInputs(ctx context.Context, rest *towerclient.REST, advertised []protocol.AuthRequestInput, given map[string]string) (map[string]string, error) {
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	headers := map[string]string{}
	for _, in := range advertised {
		value, ok := given[in.Header]
		if !ok && interactive {
			var err error
			if value, err = askRequestInput(ctx, rest, in); err != nil {
				return nil, err
			}
		}
		if value == "" {
			if in.Required {
				return nil, fmt.Errorf("the tower requires %s: pass --input %s=VALUE", inputLabel(in), inputName(in))
			}
			continue
		}
		headers[in.Header] = value
	}
	if len(headers) == 0 {
		return nil, nil
	}
	return headers, nil
}

// askRequestInput asks for one input on the terminal: a selection when the tower
// lists its values, a text field otherwise or when the list cannot be had.
func askRequestInput(ctx context.Context, rest *towerclient.REST, in protocol.AuthRequestInput) (string, error) {
	var choices []protocol.AuthInputChoice
	if in.ChoicesPath != "" {
		resp, err := rest.InputChoices(ctx, in.ChoicesPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not list the choices for %s: %v\n", inputLabel(in), err)
		}
		choices = resp.Choices
	}
	var value string
	err := requestInputForm(in, choices, &value).
		WithOutput(os.Stderr).
		WithAccessible(os.Getenv("ACCESSIBLE") != "").
		RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return "", fmt.Errorf("sign-in cancelled; nothing was stored")
	}
	return strings.TrimSpace(value), err
}

// requestInputForm builds the prompt for one input: a select over choices, the empty
// answer first for an optional input, or a text field when there is nothing to list.
func requestInputForm(in protocol.AuthRequestInput, choices []protocol.AuthInputChoice, value *string) *huh.Form {
	if len(choices) == 0 {
		placeholder := in.Placeholder
		if !in.Required && in.EmptyLabel != "" {
			placeholder = "empty: " + in.EmptyLabel
		}
		field := huh.NewInput().
			Title(inputLabel(in)).
			Description(in.Description).
			Placeholder(placeholder).
			Value(value)
		if in.Required {
			field.Validate(func(v string) error {
				if strings.TrimSpace(v) == "" {
					return fmt.Errorf("%s is required", inputLabel(in))
				}
				return nil
			})
		}
		return huh.NewForm(huh.NewGroup(field))
	}

	options := make([]huh.Option[string], 0, len(choices)+1)
	if !in.Required {
		empty := in.EmptyLabel
		if empty == "" {
			empty = "None"
		}
		options = append(options, huh.NewOption(empty, ""))
	}
	for _, c := range choices {
		label := c.Value
		if c.Label != "" && c.Label != c.Value {
			label = c.Label + "  " + c.Value
		}
		options = append(options, huh.NewOption(label, c.Value))
	}
	return huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(inputLabel(in)).
			Description(in.Description).
			Options(options...).
			Height(min(len(options)+2, 15)).
			Value(value),
	))
}

// loginPassword exchanges a username and password for a session token.
func loginPassword(ctx context.Context, rest *towerclient.REST, url, username, password string) (sessionCredentials, error) {
	name, err := readUsername(username)
	if err != nil {
		return sessionCredentials{}, err
	}
	pw, err := readLoginPassword(password)
	if err != nil {
		return sessionCredentials{}, err
	}
	resp, err := rest.SignIn(ctx, name, pw)
	if err != nil {
		return sessionCredentials{}, fmt.Errorf("sign in to %s: %w", url, err)
	}
	return sessionCredentials{TowerURL: url, Token: resp.Token, Username: name}, nil
}

// loginDiscoveredOIDC runs the OAuth2 flow the TOWER advertised and stores the result
// as this client's credential. The issuer and client come from the tower rather than
// from build flags, so one binary signs in to any deployment.
//
// The client is the mole-client from /v1/client-auth/methods: a PUBLIC client, since
// a mole client runs on the user's machine and could keep no secret. It runs PKCE with
// a loopback redirect and refreshes on its own.
func loginDiscoveredOIDC(ctx context.Context, url string, method protocol.AuthMethod, device bool) (sessionCredentials, error) {
	clientID := method.ClientID
	if method.Issuer == "" || clientID == "" {
		return sessionCredentials{}, fmt.Errorf("%s advertises OAuth2 sign-in for mole clients but no client to sign in with; "+
			"ask its operator to configure the mole-client, or pass --token", url)
	}
	cfg := oidc.Config{Issuer: method.Issuer, ClientID: clientID, Scopes: method.Scopes, CallbackPage: loginCallbackPage, Paste: pasteReader()}
	tok, err := cfg.Login(ctx, device)
	if err != nil {
		return sessionCredentials{}, err
	}
	return sessionCredentials{
		TowerURL:     url,
		Token:        tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		Expiry:       tok.Expiry,
		Issuer:       method.Issuer,
		ClientID:     clientID,
	}, nil
}

func newLogoutCmd() *cobra.Command {
	var (
		cfgPath  string
		towerURL string
	)
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Remove stored credentials",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signalContext()
			defer cancel()

			store, err := newSessionStore()
			if err != nil {
				return err
			}
			creds, err := store.load()
			if err != nil {
				return err
			}
			// Revoke server-side so the token stops working, not just locally. A
			// failure here is not fatal: the local credential still goes away.
			if creds != nil && creds.Token != "" {
				// Revoke at the tower the session actually belongs to. Only an explicit
				// --tower overrides that: resolving one from config would otherwise
				// substitute the built-in default and skip revocation entirely, leaving
				// the session live at the tower while the local file disappeared.
				url := creds.TowerURL
				if towerURL != "" {
					if resolved, err := resolveTowerURL(cfgPath, towerURL); err == nil && resolved != "" {
						url = resolved
					}
				}
				if sameTower(url, creds.TowerURL) {
					if err := towerclient.NewREST(url, auth.BearerAuthorizer(creds.Token)).SignOut(ctx); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not revoke the session at %s: %v\n", url, err)
					}
				}
			}
			if err := store.clear(); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Logged out.")
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&towerURL, "tower", "", "tower base URL")
	return cmd
}

func newWhoAmICmd() *cobra.Command {
	var (
		cfgPath  string
		towerURL string
	)
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show the identity the stored credential resolves to",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signalContext()
			defer cancel()

			cfg := config.DefaultClient()
			if err := config.LoadRole(cfgPath, config.ClientConfigPaths(), &cfg); err != nil {
				return err
			}
			if towerURL != "" {
				cfg.TowerURL = towerURL
			}
			// Fall back to the tower the stored login is for. Without this, whoami asks
			// about the built-in default and reports being signed out while a valid
			// session for another tower sits on disk.
			applyStoredTowerURL(&cfg, towerURL != "")
			if err := resolveClientAuth(ctx, &cfg); err != nil {
				return err
			}
			if cfg.Token == "" && loadSession(cfg.TowerURL) == nil {
				if signedInTo := storedSessionTower(); signedInTo != "" {
					return fmt.Errorf("not signed in to %s; the stored login is for %s "+
						"(pass --tower %s, or run `login` for this one)",
						cfg.TowerURL, signedInTo, signedInTo)
				}
				return fmt.Errorf("not signed in; run `login` first")
			}

			// Ask the TOWER who the credential resolves to. A token that parses is not
			// the same as a token the tower accepts, and the owner it maps to is the
			// part that actually matters.
			info, err := towerclient.NewREST(cfg.TowerURL, clientAuthorizer(cfg)).TowerInfo(ctx)
			if err != nil {
				return fmt.Errorf("query %s: %w", cfg.TowerURL, err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "tower:    %s\n", cfg.TowerURL)
			fmt.Fprintf(out, "provider: %s\n", info.Provider)
			if info.UserID != "" {
				fmt.Fprintf(out, "user:     %s\n", info.UserID)
			}
			if info.OwnerID != "" {
				fmt.Fprintf(out, "owner:    %s\n", info.OwnerID)
			}
			fmt.Fprintf(out, "admin:    %t\n", info.Admin)
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&towerURL, "tower", "", "tower base URL")
	return cmd
}
