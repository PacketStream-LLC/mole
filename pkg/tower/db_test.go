package tower

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/database"
	"github.com/PacketStream-LLC/mole/internal/model"
	"gorm.io/gorm"
)

type legacyTunnel struct {
	ID       string `gorm:"primaryKey;size:64"`
	ClientID string `gorm:"index;size:64"`
	Name     string `gorm:"size:191"`
}

func (legacyTunnel) TableName() string { return "tunnels" }

func TestOpenDBRenamesDuplicateTunnelNamesBeforeIndexing(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "tower.db")
	legacy, err := database.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.AutoMigrate(&legacyTunnel{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"tun-a", "tun-b"} {
		if err := legacy.Create(&legacyTunnel{ID: id, ClientID: "cli", Name: "web"}).Error; err != nil {
			t.Fatal(err)
		}
	}

	db, err := openDB(dsn)
	if err != nil {
		t.Fatalf("openDB on a database with duplicate tunnel names: %v", err)
	}
	var names []string
	if err := db.Model(&model.Tunnel{}).Order("id").Pluck("name", &names).Error; err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "web" || names[1] != "web-tun-b" {
		t.Fatalf("names after migration = %v, want [web web-tun-b]", names)
	}

	err = db.Create(&model.Tunnel{ID: "tun-c", ClientID: "cli", Name: "web"}).Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("duplicate name after migration: err = %v, want gorm.ErrDuplicatedKey", err)
	}
}
