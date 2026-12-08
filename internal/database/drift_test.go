// This file is in package database_test so it can import pkg/auth/local, which depends
// on package database.
package database_test

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"gorm.io/gorm/schema"
)

// Local copies of the auth provider's tables, mirroring the ones the migration tests
// declare. This file checks that the copies still match the originals.
type token struct {
	ID      uint   `gorm:"primaryKey"`
	Value   string `gorm:"uniqueIndex;size:191"`
	OwnerID string `gorm:"index;size:191"`
	UserID  string `gorm:"index;size:191"`
	Admin   bool
	Label   string `gorm:"size:191"`
}

type user struct {
	ID           string `gorm:"primaryKey;size:64"`
	Username     string `gorm:"uniqueIndex;size:191"`
	PasswordHash string `gorm:"size:255"`
	Admin        bool
}

type session struct {
	ID        string `gorm:"primaryKey;size:64"`
	TokenHash string `gorm:"uniqueIndex;size:64"`
	UserID    string `gorm:"index;size:64"`
}

// A field added to the real auth tables would otherwise leave the migration tests
// exercising a stale schema. Timestamp fields are excluded because the copies omit them.
func TestAuthTableCopiesMatchOriginals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		copy, real any
	}{
		{"Token", &token{}, &local.Token{}},
		{"User", &user{}, &local.User{}},
		{"Session", &session{}, &local.Session{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, want := columnsOf(t, tc.copy), columnsOf(t, tc.real)
			if got != want {
				t.Errorf("the %s copy in internal/database has drifted from pkg/auth/local.\n copy: %s\n real: %s",
					tc.name, got, want)
			}
		})
	}
}

// columnsOf renders a model's columns, types and sizes as one comparable string.
func columnsOf(t *testing.T, model any) string {
	t.Helper()
	s, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("parse %T: %v", model, err)
	}
	var cols []string
	for _, f := range s.Fields {
		switch f.DBName {
		case "created_at", "updated_at", "expires_at":
			continue
		}
		cols = append(cols, fmt.Sprintf("%s:%s:%d", f.DBName, f.DataType, f.Size))
	}
	sort.Strings(cols)
	return strings.Join(cols, " ")
}
