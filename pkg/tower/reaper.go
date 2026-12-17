package tower

import (
	"context"
	"errors"
	"time"

	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"gorm.io/gorm"
)

var errEphemeralLeaseChanged = errors.New("ephemeral lease changed during reaping")

const (
	minimumReaperInterval = 10 * time.Millisecond
	maximumReaperInterval = time.Minute
	reaperBatchSize       = 100
)

func (s *Server) startEphemeralReaper() {
	if s.cfg.Ephemeral == 0 {
		return
	}

	s.lifecycleMu.Lock()
	if s.stopped || s.reaperCancel != nil {
		s.lifecycleMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.reaperCancel = cancel
	s.reaperDone = done
	s.lifecycleMu.Unlock()

	go func() {
		defer close(done)
		interval := s.ephemeralReaperInterval()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.reapExpiredEphemeralClients(ctx, now.UTC())
			}
		}
	}()
}

func (s *Server) ephemeralReaperInterval() time.Duration {
	interval := s.cfg.Ephemeral.Duration() / 4
	if interval < minimumReaperInterval {
		return minimumReaperInterval
	}
	if interval > maximumReaperInterval {
		return maximumReaperInterval
	}
	return interval
}

func (s *Server) reapExpiredEphemeralClients(ctx context.Context, now time.Time) {
	for {
		var clientIDs []string
		if err := s.db.WithContext(ctx).Model(&model.Client{}).
			Where("ephemeral = ? AND expires_at IS NOT NULL AND expires_at <= ?", true, now).
			Limit(reaperBatchSize).Pluck("id", &clientIDs).Error; err != nil || len(clientIDs) == 0 {
			return
		}

		removed := 0
		for _, clientID := range clientIDs {
			deleted, tunnelIDs := s.deleteExpiredEphemeralClient(ctx, clientID, now)
			if !deleted {
				continue
			}
			removed++
			_ = s.own.Unregister(ctx, ownership.KindTunnel, tunnelIDs...)
			_ = s.own.Unregister(ctx, ownership.KindClient, clientID)
			if conn, ok := s.hub.client(clientID); ok {
				conn.disconnect()
			}
		}
		if len(clientIDs) < reaperBatchSize || removed == 0 {
			return
		}
	}
}

func (s *Server) deleteExpiredEphemeralClient(ctx context.Context, clientID string, now time.Time) (bool, []string) {
	var tunnelIDs []string
	deleted := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.Client{}).Where(
			"id = ? AND ephemeral = ? AND expires_at IS NOT NULL AND expires_at <= ?",
			clientID, true, now,
		).Count(&count).Error; err != nil || count != 1 {
			return err
		}
		if err := tx.Model(&model.Tunnel{}).Where("client_id = ?", clientID).
			Pluck("id", &tunnelIDs).Error; err != nil {
			return err
		}
		if err := tx.Where("client_id = ?", clientID).Delete(&model.Tunnel{}).Error; err != nil {
			return err
		}
		result := tx.Where(
			"id = ? AND ephemeral = ? AND expires_at IS NOT NULL AND expires_at <= ?",
			clientID, true, now,
		).Delete(&model.Client{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errEphemeralLeaseChanged
		}
		if err := deleteZeroRating(tx, protocol.ZeroRatingClient, clientID); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	if err != nil {
		return false, nil
	}
	return deleted, tunnelIDs
}
