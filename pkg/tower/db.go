package tower

import (
	"fmt"

	"github.com/PacketStream-LLC/mole/internal/database"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/model"
	"gorm.io/gorm"
)

// oldTrafficMinuteKey is the unique index traffic_minutes had before the tunnel joined
// its key.
const oldTrafficMinuteKey = "idx_traffic_minute_key"

// The engine comes from the DSN: a bare path is SQLite, and postgres:// or mysql://
// selects a server engine. See internal/database.
func openDB(dsn string) (*gorm.DB, error) {
	db, err := database.Open(dsn)
	if err != nil {
		return nil, err
	}
	if err := renameDuplicateTunnelNames(db); err != nil {
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	// The key of a traffic row gained the tunnel under a new index name; the old unique
	// index would still refuse a second tunnel's row for the same session.
	if db.Migrator().HasIndex(&model.TrafficMinute{}, oldTrafficMinuteKey) {
		if err := db.Migrator().DropIndex(&model.TrafficMinute{}, oldTrafficMinuteKey); err != nil {
			return nil, fmt.Errorf("migrate database: %w", err)
		}
	}
	return db, nil
}

func renameDuplicateTunnelNames(db *gorm.DB) error {
	if !db.Migrator().HasTable(&model.Tunnel{}) || db.Migrator().HasIndex(&model.Tunnel{}, "idx_tunnel_client_name") {
		return nil
	}
	var tunnels []model.Tunnel
	if err := db.Select("id", "client_id", "name").Order("client_id, name, id").Find(&tunnels).Error; err != nil {
		return err
	}
	seen := map[[2]string]bool{}
	for _, tun := range tunnels {
		key := [2]string{tun.ClientID, tun.Name}
		if !seen[key] {
			seen[key] = true
			continue
		}
		renamed := tun.Name + "-" + tun.ID
		if err := db.Table("tunnels").Where("id = ?", tun.ID).UpdateColumn("name", renamed).Error; err != nil {
			return err
		}
		logs.Errorf("tunnel %s shared the name %q with another tunnel on client %s; renamed it to %q",
			tun.ID, tun.Name, tun.ClientID, renamed)
	}
	return nil
}
