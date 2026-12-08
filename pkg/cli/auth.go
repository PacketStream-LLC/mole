package cli

import (
	"context"

	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/spf13/cobra"
)

// defaultTowerURL is a distribution's default tower, used only when the user chose
// none.
var defaultTowerURL string

func applyDefaultTowerURL(cfg *config.ClientConfig) {
	if defaultTowerURL == "" {
		return
	}
	if cfg.TowerURL == "" || cfg.TowerURL == config.DefaultClient().TowerURL {
		cfg.TowerURL = defaultTowerURL
	}
}

func resolveClientAuth(_ context.Context, cfg *config.ClientConfig) error {
	applyDefaultTowerURL(cfg)
	return nil
}

// clientAuthorizer prefers an explicit token (--token, MOLE_TOKEN, config) over the
// stored login for this tower. With neither, requests go out unauthenticated.
func clientAuthorizer(cfg config.ClientConfig) auth.AuthorizeHook {
	if cfg.Token != "" {
		return auth.BearerAuthorizer(cfg.Token)
	}
	if s := loadSession(cfg.TowerURL); s != nil {
		return s.authorize
	}
	return auth.BearerAuthorizer("")
}

// Every build gets login/logout/whoami: a client's credential is its user identity.
func addAuthCommands(root *cobra.Command) {
	root.AddCommand(newLoginCmd(), newLogoutCmd(), newWhoAmICmd())
}
