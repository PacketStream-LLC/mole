package local

import (
	"context"
	"fmt"

	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/pkg/ownership"
	"gorm.io/gorm"
)

// Store is the local ownership store: ownership lives in the tower's database as
// owner_id columns. A tunnel has no owner column and is owned through the client
// that exports it, so tunnel queries join through clients.
type Store struct {
	db *gorm.DB
}

// NewStore returns a local ownership Store using the given database handle.
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// Register checks the record and sets the owner column. It does not create rows:
// registering an id the tower never persisted is a programming error.
func (g *Store) Register(ctx context.Context, r ownership.Resource) error {
	if r.ID == "" {
		return fmt.Errorf("ownership: resource id is required")
	}
	tx := g.db.WithContext(ctx)

	switch r.Kind {
	case ownership.KindClient:
		if r.OwnerID == "" {
			return fmt.Errorf("ownership: owner id is required for %s", r.Kind)
		}
		return affectOne(tx.Model(&model.Client{}).
			Where("id = ?", r.ID).
			Update("owner_id", r.OwnerID), r)
	case ownership.KindServer:
		if r.OwnerID == "" {
			return fmt.Errorf("ownership: owner id is required for %s", r.Kind)
		}
		return affectOne(tx.Model(&model.Server{}).
			Where("id = ?", r.ID).
			Update("owner_id", r.OwnerID), r)
	case ownership.KindTunnel:
		// A tunnel is owned through its client. Check that the stated parent matches what
		// was persisted, so a mismatch cannot grant the wrong owner.
		if r.Parent == nil || r.Parent.ID == "" {
			return fmt.Errorf("ownership: tunnel %s requires a parent client", r.ID)
		}
		var count int64
		if err := tx.Model(&model.Tunnel{}).
			Where("id = ? AND client_id = ?", r.ID, r.Parent.ID).
			Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("ownership: tunnel %s is not exported by client %s", r.ID, r.Parent.ID)
		}
		return nil
	default:
		return fmt.Errorf("ownership: unknown kind %q", r.Kind)
	}
}

// affectOne turns a no-op update into an error, so registering a resource the tower
// never persisted fails.
func affectOne(tx *gorm.DB, r ownership.Resource) error {
	if tx.Error != nil {
		return tx.Error
	}
	if tx.RowsAffected == 0 {
		return fmt.Errorf("ownership: no %s row with id %s", r.Kind, r.ID)
	}
	return nil
}

// Unregister is a no-op: the ownership record is the resource row, which the tower
// has already deleted.
func (g *Store) Unregister(ctx context.Context, kind ownership.Kind, resourceIDs ...string) error {
	switch kind {
	case ownership.KindClient, ownership.KindServer, ownership.KindTunnel:
		return nil
	default:
		return fmt.Errorf("ownership: unknown kind %q", kind)
	}
}

// IsOwnedBy reports whether the resource is owned by ownerID. An empty owner id
// never matches, so an unowned resource is not reachable by a principal with no owner.
func (g *Store) IsOwnedBy(ctx context.Context, ownerID string, kind ownership.Kind, resourceID string) (bool, error) {
	if ownerID == "" || resourceID == "" {
		return false, nil
	}

	tx := g.db.WithContext(ctx)
	var count int64

	switch kind {
	case ownership.KindClient:
		tx = tx.Model(&model.Client{}).Where("id = ? AND owner_id = ?", resourceID, ownerID)
	case ownership.KindServer:
		tx = tx.Model(&model.Server{}).Where("id = ? AND owner_id = ?", resourceID, ownerID)
	case ownership.KindTunnel:
		tx = tx.Model(&model.Tunnel{}).
			Joins("JOIN clients ON clients.id = tunnels.client_id").
			Where("tunnels.id = ? AND clients.owner_id = ?", resourceID, ownerID)
	default:
		return false, fmt.Errorf("ownership: unknown kind %q", kind)
	}

	if err := tx.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// ListOwnedClients returns client ids owned by ownerID, applying the optional
// name query and pagination.
func (g *Store) ListOwnedClients(ctx context.Context, ownerID string, q ownership.SearchParams) ([]string, error) {
	if ownerID == "" {
		return nil, nil
	}
	tx := g.db.WithContext(ctx).Model(&model.Client{}).Where("owner_id = ?", ownerID)
	if q.Query != "" {
		tx = tx.Where("name LIKE ?", "%"+q.Query+"%")
	}
	if q.Limit > 0 {
		tx = tx.Limit(q.Limit)
	}
	if q.Offset > 0 {
		tx = tx.Offset(q.Offset)
	}
	var ids []string
	if err := tx.Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

var _ ownership.Store = (*Store)(nil)
