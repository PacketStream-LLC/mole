package agent

import (
	"context"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"golang.org/x/sync/singleflight"
)

const (
	brokerReuseWindow = 30 * time.Second
	sharedBrokerLimit = 20 * time.Second
)

type brokeredSession struct {
	resp    protocol.BrokerResponsePayload
	expires time.Time
}

type brokerCache struct {
	mu      sync.Mutex
	entries map[string]brokeredSession
	flight  singleflight.Group
}

func newBrokerCache() *brokerCache {
	return &brokerCache{entries: make(map[string]brokeredSession)}
}

func (c *brokerCache) reusable(tunnelID string) (protocol.BrokerResponsePayload, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[tunnelID]
	if !ok || time.Now().After(e.expires) {
		delete(c.entries, tunnelID)
		return protocol.BrokerResponsePayload{}, false
	}
	return e.resp, true
}

func (c *brokerCache) remember(tunnelID string, resp protocol.BrokerResponsePayload) {
	if resp.Mode != protocol.ModeRelayed {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[tunnelID] = brokeredSession{resp: resp, expires: time.Now().Add(brokerReuseWindow)}
}

func (c *brokerCache) forget(tunnelID, ticket string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[tunnelID]; ok && e.resp.Ticket == ticket {
		delete(c.entries, tunnelID)
	}
}

func (c *brokerCache) shared(ctx context.Context, tunnelID string, forceRelay bool,
	broker func(context.Context) (protocol.BrokerResponsePayload, error)) (protocol.BrokerResponsePayload, error) {
	key := tunnelID
	if forceRelay {
		key += "\x00relay"
	}
	ch := c.flight.DoChan(key, func() (any, error) {
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedBrokerLimit)
		defer cancel()
		return broker(detached)
	})
	select {
	case <-ctx.Done():
		return protocol.BrokerResponsePayload{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return protocol.BrokerResponsePayload{}, res.Err
		}
		return res.Val.(protocol.BrokerResponsePayload), nil
	}
}
