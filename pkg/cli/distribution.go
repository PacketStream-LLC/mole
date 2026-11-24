package cli

import "github.com/PacketStream-LLC/mole/pkg/oidc"

// Distribution hooks.
//
// A distribution is a build of mole with a vendor's extensions applied: its own
// module imports this one, registers what it adds from an init function, and calls
// ExecuteClient / ExecuteServer from its own main. Nothing here is set by the core
// build. Call these from init only: the commands read them once, when they are built.

// SetDefaultTowerURL sets the tower a client talks to when the user named none. The
// user still overrides it with --tower, MOLE_TOWER_URL or the config file.
func SetDefaultTowerURL(url string) { defaultTowerURL = url }

// SetLoginCallbackPage sets the page the browser shows when `mole login` returns from
// the issuer, in place of the plain message.
func SetLoginCallbackPage(page func(oidc.CallbackResult) []byte) { loginCallbackPage = page }

// LoginInput gives one of the tower's sign-in inputs its own flag on `mole login`, so
// `--project ID` stands in for `--input project=ID`.
type LoginInput struct {
	// Flag is the flag's name; Input is the advertised input's name or header.
	Flag, Input, Usage string
	// Prompt, when set, is what the terminal says when it asks for the input.
	Prompt string
}

// AddLoginInput adds in as a flag on `mole login`.
func AddLoginInput(in LoginInput) {
	loginInputFlags = append(loginInputFlags, loginInputFlag{
		flag: in.Flag, input: in.Input, usage: in.Usage, prompt: in.Prompt,
	})
}
