package local

import (
	"errors"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	return db
}

func TestCreateAndFindUser(t *testing.T) {
	db := testDB(t)
	created, err := CreateUser(db, "  Alice  ", "hunter2-longer", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Username != "alice" {
		t.Errorf("username should be normalized, got %q", created.Username)
	}

	// Lookup is case-insensitive because writes normalize.
	found, err := FindUser(db, "ALICE")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if found.ID != created.ID {
		t.Errorf("got id %q, want %q", found.ID, created.ID)
	}

	if _, err := FindUser(db, "nobody"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("want ErrUserNotFound, got %v", err)
	}
	if _, err := GetUser(db, "usr_missing"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("want ErrUserNotFound, got %v", err)
	}
}

func TestSetPasswordByIDRevokesSessions(t *testing.T) {
	db := testDB(t)
	u, err := CreateUser(db, "bob", "hunter2-longer", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	token, _, err := SignIn(db, "bob", "hunter2-longer")
	if err != nil {
		t.Fatalf("signin: %v", err)
	}
	if _, ok := lookupSession(db, token); !ok {
		t.Fatal("session should be valid before the password change")
	}

	if err := SetPasswordByID(db, u.ID, "different-password"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	if _, ok := lookupSession(db, token); ok {
		t.Error("changing the password must end existing sessions")
	}
	if _, _, err := SignIn(db, "bob", "different-password"); err != nil {
		t.Errorf("new password should work: %v", err)
	}

	if err := SetPasswordByID(db, u.ID, "short"); err == nil {
		t.Error("a short password must be rejected")
	}
	if err := SetPasswordByID(db, "usr_missing", "hunter2-longer"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("want ErrUserNotFound, got %v", err)
	}
}

func TestSetAdminRevokesSessionsOnDemotion(t *testing.T) {
	db := testDB(t)
	if _, err := CreateUser(db, "root", "hunter2-longer", true); err != nil {
		t.Fatalf("create root: %v", err)
	}
	u, err := CreateUser(db, "carol", "hunter2-longer", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := SetAdmin(db, u.ID, true); err != nil {
		t.Fatalf("grant admin: %v", err)
	}
	got, _ := GetUser(db, u.ID)
	if !got.Admin {
		t.Fatal("admin should be granted")
	}

	token, _, err := SignIn(db, "carol", "hunter2-longer")
	if err != nil {
		t.Fatalf("signin: %v", err)
	}
	if err := SetAdmin(db, u.ID, false); err != nil {
		t.Fatalf("revoke admin: %v", err)
	}
	if _, ok := lookupSession(db, token); ok {
		t.Error("demotion must end existing sessions")
	}
	got, _ = GetUser(db, u.ID)
	if got.Admin {
		t.Error("admin should be revoked")
	}
}

// An instance with no admin cannot mint one back through the API, so the last
// admin must be protected from both demotion and deletion.
func TestLastAdminIsProtected(t *testing.T) {
	db := testDB(t)
	root, err := CreateUser(db, "root", "hunter2-longer", true)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := CreateUser(db, "plain", "hunter2-longer", false); err != nil {
		t.Fatalf("create plain: %v", err)
	}

	if err := SetAdmin(db, root.ID, false); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("demoting the last admin: want ErrLastAdmin, got %v", err)
	}
	if err := DeleteUser(db, root.ID); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("deleting the last admin: want ErrLastAdmin, got %v", err)
	}
	if got, _ := GetUser(db, root.ID); got == nil || !got.Admin {
		t.Error("the last admin must survive both attempts")
	}

	// With a second admin present, the first may be removed.
	second, err := CreateUser(db, "second", "hunter2-longer", true)
	if err != nil {
		t.Fatalf("create second: %v", err)
	}
	if err := DeleteUser(db, root.ID); err != nil {
		t.Errorf("deleting an admin with another present should work: %v", err)
	}
	if got, _ := GetUser(db, second.ID); got == nil {
		t.Error("the remaining admin should still exist")
	}
}

func TestDeleteUserRemovesSessions(t *testing.T) {
	db := testDB(t)
	if _, err := CreateUser(db, "root", "hunter2-longer", true); err != nil {
		t.Fatalf("create root: %v", err)
	}
	u, err := CreateUser(db, "dave", "hunter2-longer", false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	token, _, err := SignIn(db, "dave", "hunter2-longer")
	if err != nil {
		t.Fatalf("signin: %v", err)
	}

	if err := DeleteUser(db, u.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := lookupSession(db, token); ok {
		t.Error("a deleted user's session must not resolve")
	}
	var sessions int64
	db.Model(&Session{}).Where("user_id = ?", u.ID).Count(&sessions)
	if sessions != 0 {
		t.Errorf("session rows should be gone, found %d", sessions)
	}
	if err := DeleteUser(db, u.ID); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("second delete: want ErrUserNotFound, got %v", err)
	}
}

// The account view handed to the transport layer must have nowhere to put a hash.
func TestAccountInfoCarriesNoCredential(t *testing.T) {
	db := testDB(t)
	u, err := CreateUser(db, "erin", "hunter2-longer", true)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	info := accountInfo(*u)
	if info.Username != "erin" || !info.Admin || info.ID != u.ID {
		t.Errorf("unexpected projection: %+v", info)
	}
	if u.PasswordHash == "" {
		t.Fatal("the model should carry a hash")
	}
}
