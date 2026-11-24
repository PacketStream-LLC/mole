package transport

import (
	"context"
	"fmt"
	"sync"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

type Pool struct {
	mu       sync.Mutex
	sessions map[protocol.Endpoint]Session
}

func NewPool() *Pool {
	return &Pool{sessions: make(map[protocol.Endpoint]Session)}
}

func (p *Pool) Get(ctx context.Context, ep protocol.Endpoint, cfg DialConfig) (Session, error) {
	p.mu.Lock()
	if s, ok := p.sessions[ep]; ok {
		p.mu.Unlock()
		return s, nil
	}
	p.mu.Unlock()

	t, err := Get(ep.Transport)
	if err != nil {
		return nil, fmt.Errorf("tower brokered transport %q: %w", ep.Transport, err)
	}
	cfg.Address = ep.Address
	s, err := t.Dial(ctx, cfg)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if existing, ok := p.sessions[ep]; ok {
		_ = s.Close()
		return existing, nil
	}
	p.sessions[ep] = s
	return s, nil
}

func (p *Pool) Drop(ep protocol.Endpoint) {
	p.mu.Lock()
	s, ok := p.sessions[ep]
	delete(p.sessions, ep)
	p.mu.Unlock()
	if ok {
		_ = s.Close()
	}
}

func (p *Pool) Close() {
	p.mu.Lock()
	sessions := p.sessions
	p.sessions = make(map[protocol.Endpoint]Session)
	p.mu.Unlock()
	for _, s := range sessions {
		_ = s.Close()
	}
}
