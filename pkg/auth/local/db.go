package local

import (
	"fmt"

	"github.com/PacketStream-LLC/mole/internal/database"
	"gorm.io/gorm"
)

// Migrate creates this package's tables. It is idempotent.
func Migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(&Token{}, &User{}, &Session{}); err != nil {
		return fmt.Errorf("local: migrate: %w", err)
	}
	return nil
}

// OpenDB opens the tower's database and migrates only this package's tables, so
// accounts can be administered without a running tower.
func OpenDB(dsn string) (*gorm.DB, error) {
	db, err := database.Open(dsn)
	if err != nil {
		// The DSN is left out of the error: it can carry a password.
		return nil, err
	}
	if err := db.AutoMigrate(&Token{}, &User{}, &Session{}); err != nil {
		return nil, fmt.Errorf("local: migrate: %w", err)
	}
	return db, nil
}

// ListUsers returns all local accounts, ordered by username.
func ListUsers(db *gorm.DB) ([]User, error) {
	var users []User
	if err := db.Order("username").Find(&users).Error; err != nil {
		return nil, err
	}
	return users, nil
}
