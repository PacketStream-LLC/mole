package cli

// Client sign-in. Whoever is signed in owns the tunnels the client exports. The tower
// is asked how to authenticate (GET /v1/auth/methods), so one binary works against a
// password deployment and an OIDC one.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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

// sessionCredentials is a stored sign-in for one tower. An OAuth2 sign-in keeps its
// refresh token, public client and issuer so a daemon outlives its access token.
// Headers are the extra inputs the tower asked for at sign-in, sent with every request.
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

// sessionStore persists sessionCredentials next to the OIDC credential file, mode 0600.
type sessionStore struct{ path string }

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

// lock serializes refreshing across mole processes sharing this login. The issuer
// rotates the refresh token on every refresh and revokes the whole login when a spent
// one is presented.
//
// It is an O_EXCL lock file, not flock, so it works the same on Windows. A lock older
// than any refresh takes was left by a process that died holding it.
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

// session is a stored login in use: it refreshes and re-saves the access token once it
// expires.
type session struct {
	store *sessionStore
	mu    sync.Mutex
	creds sessionCredentials
}

// loadSession returns the stored login for towerURL, or nil. A login for a different
// tower is ignored.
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

// token returns a current access token. A password sign-in has nothing to refresh with
// and returns its token as stored.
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

// storedSessionTower returns the tower a stored login is for, or empty. The login is
// the only record of that URL: nothing writes it into a config file.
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

// applyStoredTowerURL points cfg at the tower a stored login belongs to. Anything
// explicit wins (--tower, a config file, MOLE_TOWER_URL); only the built-in default is
// replaced.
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

// readLoginPassword reads a password without echoing it. --password and MOLE_PASSWORD
// are for scripted use; an argument is visible in the process list.
func readLoginPassword(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if env := os.Getenv("MOLE_PASSWORD"); env != "" {
		return env, nil
	}
	if loginAsker != nil {
		return loginAsker.ask(askMessage{Ask: "password", Label: "Password", Secret: true})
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
	if loginAsker != nil {
		return loginAsker.ask(askMessage{Ask: "username", Label: "Username"})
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

// pickMethod chooses the flow from what the tower advertises. Password wins when both
// are offered: it needs no browser.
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

// loginInputFlag gives a sign-in input its own flag on `mole login`. See AddLoginInput.
type loginInputFlag struct {
	// input is the advertised input's name or header.
	flag, input, usage string
	// prompt, when set, is what the terminal asks for the input.
	prompt string
}

var loginInputFlags []loginInputFlag

// loginCallbackPage is the page a distribution shows the browser when `mole login`
// returns from the issuer. Nil keeps the plain message.
var loginCallbackPage func(oidc.CallbackResult) []byte

// asker asks the program driving `mole login --ask-json` what a terminal would be asked.
type asker struct {
	in  *bufio.Reader
	out io.Writer
}

// askMessage is one question: Ask names it (username, password, or a sign-in input),
// and Choices, when the tower lists them, are the only answers it takes.
type askMessage struct {
	Ask         string                     `json:"ask"`
	Label       string                     `json:"label"`
	Description string                     `json:"description,omitempty"`
	Secret      bool                       `json:"secret,omitempty"`
	Choices     []protocol.AuthInputChoice `json:"choices,omitempty"`
}

// loginAsker is set for the one `mole login --ask-json` this process runs.
var loginAsker *asker

func (a *asker) ask(m askMessage) (string, error) {
	if err := json.NewEncoder(a.out).Encode(m); err != nil {
		return "", err
	}
	line, err := a.in.ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("sign-in cancelled; nothing was stored")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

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
		askJSON     bool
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
			if askJSON {
				loginAsker = &asker{in: bufio.NewReader(cmd.InOrStdin()), out: cmd.OutOrStdout()}
			}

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
	cmd.Flags().BoolVar(&askJSON, "ask-json", false,
		"for a program driving sign-in, such as the Mac app: what a terminal would be asked is written "+
			"to stdout as one JSON object per line, and answered by one line on stdin")
	cmd.Flags().StringArrayVar(&inputs, "input", nil,
		"answer an input the tower asks for at sign-in, as NAME=VALUE where NAME is the input's name "+
			"or header (repeatable; e.g. --input project=ID). Inputs not given are offered on a terminal")
	for i, f := range inputFlags {
		cmd.Flags().StringVar(&inputValues[i], f.flag, "", f.usage)
	}
	return cmd
}

// requireInputs makes every sign-in input required. A mole client acts for one owner,
// so the empty answer a web UI may give is not one it can sign in with. The tower
// already sends them required; this covers one that does not yet.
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

// collectRequestInputs answers the inputs the tower asked for at sign-in: from --input,
// otherwise asked on a terminal. rest carries the new credential, for inputs whose
// values the tower can list.
func collectRequestInputs(ctx context.Context, rest *towerclient.REST, advertised []protocol.AuthRequestInput, given map[string]string) (map[string]string, error) {
	interactive := loginAsker != nil || term.IsTerminal(int(os.Stdin.Fd()))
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

// askRequestInput asks for one input on the terminal: a selection when the tower lists
// its values, a text field otherwise or when the list cannot be had.
func askRequestInput(ctx context.Context, rest *towerclient.REST, in protocol.AuthRequestInput) (string, error) {
	var choices []protocol.AuthInputChoice
	if in.ChoicesPath != "" {
		resp, err := rest.InputChoices(ctx, in.ChoicesPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not list the choices for %s: %v\n", inputLabel(in), err)
		}
		choices = resp.Choices
	}
	if loginAsker != nil {
		return loginAsker.ask(askMessage{Ask: inputName(in), Label: inputLabel(in), Description: in.Description, Choices: choices})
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

// requestInputForm puts the empty answer first for an optional input.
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

// loginDiscoveredOIDC runs the OAuth2 flow the tower advertised and stores the result
// as this client's credential. The client is the mole-client from
// /v1/client-auth/methods, a public client: it runs PKCE with a loopback redirect and
// refreshes on its own.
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
			// Revoke server-side so the token stops working. A failure is not fatal:
			// the local credential still goes away.
			if creds != nil && creds.Token != "" {
				// Revoke at the tower the session belongs to. Only an explicit --tower
				// overrides that: one resolved from config could be the built-in
				// default, leaving the session live at its tower.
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

// whoamiJSON is `mole whoami --json`: what the text lines say, for a program to read.
type whoamiJSON struct {
	Tower    string `json:"tower"`
	Provider string `json:"provider"`
	User     string `json:"user,omitempty"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	// Inputs are the sign-in inputs the tower can name, by input name: "project": "Acme".
	Inputs  map[string]string `json:"inputs,omitempty"`
	Console string            `json:"console,omitempty"`
	Owner   string            `json:"owner,omitempty"`
	Admin   bool              `json:"admin"`
}

// inputNames is what the sign-in inputs were answered with, by name ("project": "Acme"),
// for the inputs whose choices the tower lists. An id alone says nothing to a person; an
// input the tower cannot name is left out.
func inputNames(ctx context.Context, rest *towerclient.REST, headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	resp, err := rest.ClientAuthMethods(ctx)
	if err != nil {
		return nil
	}
	names := map[string]string{}
	for _, m := range resp.Methods {
		for _, in := range m.RequestInputs {
			name := strings.ToLower(inputName(in))
			value := headers[in.Header]
			if value == "" || in.ChoicesPath == "" || names[name] != "" {
				continue
			}
			choices, err := rest.InputChoices(ctx, in.ChoicesPath)
			if err != nil {
				continue
			}
			for _, c := range choices.Choices {
				if c.Value == value {
					names[name] = c.Label
				}
			}
		}
	}
	return names
}

// consoleURL is the address to open in a browser to manage tunnels, from what the tower
// says of its console: nothing from a tower that predates the field (its own address is
// then the best guess), a path on the tower, a full URL elsewhere, or empty for none.
func consoleURL(towerURL string, advertised *string) string {
	if advertised == nil {
		return towerURL
	}
	if strings.HasPrefix(*advertised, "/") {
		return strings.TrimRight(towerURL, "/") + *advertised
	}
	return *advertised
}

func newWhoAmICmd() *cobra.Command {
	var (
		cfgPath  string
		towerURL string
		asJSON   bool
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
			// Fall back to the tower the stored login is for, not the built-in default.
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

			// Ask the tower who the credential resolves to: a token that parses is not
			// one the tower accepts.
			info, err := towerclient.NewREST(cfg.TowerURL, clientAuthorizer(cfg)).TowerInfo(ctx)
			if err != nil {
				return fmt.Errorf("query %s: %w", cfg.TowerURL, err)
			}
			who := whoamiJSON{
				Tower:    cfg.TowerURL,
				Provider: info.Provider,
				User:     info.UserID,
				Console:  consoleURL(cfg.TowerURL, info.ConsoleURL),
				Owner:    info.OwnerID,
				Admin:    info.Admin,
			}
			// Who that is to a person, when the provider knows.
			if p := info.Profile; p != nil {
				who.Name, who.Username = p.DisplayName, p.Username
			}
			if s := loadSession(cfg.TowerURL); s != nil {
				who.Inputs = inputNames(ctx, towerclient.NewREST(cfg.TowerURL, clientAuthorizer(cfg)), s.headers())
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(who)
			}
			line := func(key, value string) {
				if value != "" {
					fmt.Fprintf(out, "%-9s %s\n", key+":", value)
				}
			}
			line("tower", who.Tower)
			line("provider", who.Provider)
			line("user", who.User)
			line("name", who.Name)
			line("username", who.Username)
			for _, name := range slices.Sorted(maps.Keys(who.Inputs)) {
				line(name, who.Inputs[name])
			}
			line("console", who.Console)
			line("owner", who.Owner)
			fmt.Fprintf(out, "admin:    %t\n", who.Admin)
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	cmd.Flags().StringVar(&towerURL, "tower", "", "tower base URL")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print it as JSON")
	return cmd
}
