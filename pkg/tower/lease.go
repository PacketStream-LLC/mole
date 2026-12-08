package tower

import (
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// newEphemeralLease returns the stored deadline and the client's renewal advice. A
// zero lifetime means a non-expiring client: no deadline and nothing to renew.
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
