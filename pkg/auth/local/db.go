package local

import (
	"fmt"

	"github.com/PacketStream-LLC/mole/internal/database"
	"gorm.io/gorm"
)

// Migrate creates this package's tables. It is idempotent, so callers that cannot
// know whether another has already run it may call it freely.
func Migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(&Token{}, &User{}, &Session{}); err != nil {
		return fmt.Errorf("local: migrate: %w", err)
	}
	return nil
}

// OpenDB opens the tower's database and migrates only this package's tables.
//
// It exists so account administration can run without starting a tower: creating the
// first account has to be possible before any credential exists, which rules out
// doing it over the authenticated API.
//
// The engine is taken from the DSN, so the CLI reaches the same database the tower
// uses whichever engine backs it.
func OpenDB(dsn string) (*gorm.DB, error) {
	db, err := database.Open(dsn)
	if err != nil {
		// The DSN is not included: it can carry a password now that this accepts
		// server engines.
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
