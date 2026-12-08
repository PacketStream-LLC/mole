package cli

import "github.com/PacketStream-LLC/mole/pkg/oidc"

// Distribution hooks, for a vendor's build of mole. Call them from init only: the
// commands read them once, when they are built.

// SetDefaultTowerURL sets the tower a client talks to when the user named none.
func SetDefaultTowerURL(url string) { defaultTowerURL = url }

// SetLoginCallbackPage sets the page the browser shows when `mole login` returns from
// the issuer.
func SetLoginCallbackPage(page func(oidc.CallbackResult) []byte) { loginCallbackPage = page }

// LoginInput gives one of the tower's sign-in inputs its own flag on `mole login`:
// `--project ID` for `--input project=ID`.
type LoginInput struct {
	// Input is the advertised input's name or header.
	Flag, Input, Usage string
	// Prompt, when set, is what the terminal asks for the input.
	Prompt string
}

// AddLoginInput adds in as a flag on `mole login`.
func AddLoginInput(in LoginInput) {
	loginInputFlags = append(loginInputFlags, loginInputFlag{
		flag: in.Flag, input: in.Input, usage: in.Usage, prompt: in.Prompt,
	})
}
