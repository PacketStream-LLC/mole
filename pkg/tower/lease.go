package tower

import (
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// newEphemeralLease returns the persisted deadline and client-facing renewal advice.
// A zero lifetime deliberately creates a non-expiring, consume-only client: there is
// no deadline to renew and the reaper remains disabled.
func (s *Server) newEphemeralLease(now time.Time) (*time.Time, protocol.Lease) {
	lifetime := s.cfg.Ephemeral.Duration()
	if lifetime == 0 {
		return nil, protocol.Lease{}
	}

	expiresAt := now.UTC().Add(lifetime)
	return &expiresAt, protocol.Lease{
		ExpiresAt:         expiresAt.Format(time.RFC3339Nano),
		RenewAfterSeconds: lifetime.Seconds() / 2,
	}
}
