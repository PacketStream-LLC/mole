// Package providers is the single wiring seam for auth providers.
//
// Importing this package (for its side effects) registers every provider that is
// enabled in the current build. The composition root blank-imports it exactly
// once and never needs to change as providers are added.
//
// # Always-on providers
//
// The built-in "local" provider (Token table + owner_id scoping) is registered
// unconditionally, so a default `go build` ships a working, self-contained tower.
//
// # Adding a vendor provider
//
// A vendor provider lives in the vendor's own module -- a distribution of mole. It
// self-registers from its init() via auth.Register, and the distribution's main
// imports it before calling pkg/cli. Nothing in this module names it, so this build
// needs none of its dependencies.
package providers

import (
	// Register the built-in "local" provider (username/password + agent tokens,
	// owner_id scoping). Always enabled so the default build is self-contained.
	_ "github.com/PacketStream-LLC/mole/pkg/auth/local"

	// Register the generic "oauth2" provider. It depends only on standard OIDC, so
	// it carries no vendor coupling and stays in the default build.
	_ "github.com/PacketStream-LLC/mole/pkg/auth/providers/oauth2"
)
