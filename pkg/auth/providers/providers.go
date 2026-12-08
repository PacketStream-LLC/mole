// Package providers registers every auth provider enabled in this build. The
// composition root blank-imports it once. A vendor provider lives in its own module
// and registers itself with auth.Register.
package providers

import (
	// The built-in "local" provider, always on so the default build is self-contained.
	_ "github.com/PacketStream-LLC/mole/pkg/auth/local"

	// The generic "oauth2" provider depends only on standard OIDC.
	_ "github.com/PacketStream-LLC/mole/pkg/auth/providers/oauth2"
)
