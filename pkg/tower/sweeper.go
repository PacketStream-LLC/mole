package tower

import (
	"context"
	"time"

	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
)

// An ephemeral server deletes its own row when it stops cleanly. The sweeper handles
// the one that did not: the tower notes when it last saw each ephemeral server
// connected, and removes any that has stayed away longer than the server grace. The
// grace is what keeps a server riding out a brief disconnect from losing its identity.

// touchServers records that the given ephemeral servers are connected now.
func (s *Server) touchServers(ctx context.Context, ids ...string) {
	if len(ids) == 0 {
		return
	}
	_ = s.db.WithContext(ctx).Model(&model.Server{}).
		Where("ephemeral = ? AND id IN ?", true, ids).
		Update("last_seen_at", time.Now().UTC()).Error
}

func (s *Server) startServerSweeper() {
	grace := s.cfg.ServerGrace.Duration()
	if grace <= 0 {
		return
	}
	s.lifecycleMu.Lock()
	if s.stopped || s.sweepCancel != nil {
		s.lifecycleMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.sweepCancel = cancel
	s.sweepDone = done
	s.lifecycleMu.Unlock()

	interval := min(max(grace/4, minimumReaperInterval), maximumReaperInterval)
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.sweepServers(ctx, now.UTC(), grace)
			}
		}
	}()
}

// sweepServers refreshes the connected ephemeral servers and removes the ones gone
// for longer than grace.
func (s *Server) sweepServers(ctx context.Context, now time.Time, grace time.Duration) {
	connected := s.hub.serverIDs()
	s.touchServers(ctx, connected...)

	var stale []string
	if err := s.db.WithContext(ctx).Model(&model.Server{}).
		Where("ephemeral = ? AND last_seen_at IS NOT NULL AND last_seen_at < ?", true, now.Add(-grace)).
		Limit(reaperBatchSize).Pluck("id", &stale).Error; err != nil {
		return
	}
	for _, id := range stale {
		// Connected to this tower after all, e.g. it reconnected since the query.
		if _, ok := s.hub.server(id); ok {
			continue
		}
		result := s.db.WithContext(ctx).
			Where("id = ? AND ephemeral = ? AND last_seen_at < ?", id, true, now.Add(-grace)).
			Delete(&model.Server{})
		if result.Error == nil && result.RowsAffected == 1 {
			_ = s.own.Unregister(ctx, ownership.KindServer, id)
		}
	}
}
