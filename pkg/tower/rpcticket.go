package tower

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

const defaultRPCTicketTTL = 30 * time.Second

type rpcTicket struct {
	role      string
	agentID   string
	identity  rpcIdentity
	expiresAt time.Time
}

type rpcIdentity struct {
	userID string
	admin  bool
}

type rpcTicketStore struct {
	mu      sync.Mutex
	pending map[string]rpcTicket
	ttl     time.Duration
	now     func() time.Time
}

func newRPCTicketStore(ttl time.Duration) *rpcTicketStore {
	return &rpcTicketStore{
		pending: make(map[string]rpcTicket),
		ttl:     ttl,
		now:     time.Now,
	}
}

func (s *rpcTicketStore) issue(role, agentID string, identity rpcIdentity) (string, error) {
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		return "", fmt.Errorf("generate RPC ticket: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(secretBytes)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.removeExpiredLocked(now)
	s.pending[secret] = rpcTicket{
		role:      role,
		agentID:   agentID,
		identity:  identity,
		expiresAt: now.Add(s.ttl),
	}
	return secret, nil
}

// consume removes a ticket before validating its binding. A guessed or mistakenly
// presented ticket can never be replayed against a different endpoint afterwards.
func (s *rpcTicketStore) consume(secret, role, agentID string) (rpcIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.removeExpiredLocked(now)
	ticket, ok := s.pending[secret]
	if !ok {
		return rpcIdentity{}, false
	}
	delete(s.pending, secret)
	if ticket.role != role || ticket.agentID != agentID || !ticket.expiresAt.After(now) {
		return rpcIdentity{}, false
	}
	return ticket.identity, true
}

func (s *rpcTicketStore) removeExpiredLocked(now time.Time) {
	for secret, ticket := range s.pending {
		if !ticket.expiresAt.After(now) {
			delete(s.pending, secret)
		}
	}
}
