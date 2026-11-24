package cli

import (
	"context"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/spf13/cobra"
)

// defaultTowerURL is a distribution's default tower (SetDefaultTowerURL). It applies
// only when the user has not chosen a tower, so it stays overridable.
var defaultTowerURL string

// applyDefaultTowerURL points cfg at the build's default tower when none is configured.
func applyDefaultTowerURL(cfg *config.ClientConfig) {
	if defaultTowerURL == "" {
		return
	}
	if cfg.TowerURL == "" || cfg.TowerURL == config.DefaultClient().TowerURL {
		cfg.TowerURL = defaultTowerURL
	}
}

// resolveClientAuth settles which tower a client command talks to. The credential
// itself is chosen per request by clientAuthorizer.
func resolveClientAuth(_ context.Context, cfg *config.ClientConfig) error {
	applyDefaultTowerURL(cfg)
	return nil
}

// clientAuthorizer returns how a client command authenticates to the tower: an
// explicit token (--token, MOLE_TOKEN, config) as-is, otherwise the stored login for
// this tower -- refreshed as it expires and carrying the extra inputs the tower asked
// for at sign-in. With neither, requests go out unauthenticated.
func clientAuthorizer(cfg config.ClientConfig) auth.AuthorizeHook {
	if cfg.Token != "" {
		return auth.BearerAuthorizer(cfg.Token)
	}
	if s := loadSession(cfg.TowerURL); s != nil {
		return s.authorize
	}
	return auth.BearerAuthorizer("")
}

// addAuthCommands attaches login/logout/whoami to the client root. A client's
// credential is its user identity, so every build needs them; the flow is discovered
// from the tower.
func addAuthCommands(root *cobra.Command) {
	root.AddCommand(newLoginCmd(), newLogoutCmd(), newWhoAmICmd())
}
