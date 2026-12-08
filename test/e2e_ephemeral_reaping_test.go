package e2e

// The tower's ephemeral lifetime: how long a client on a lease survives without renewing
// it. This removes clients that were killed and could not delete their own row;
// e2e_ephemeral_test.go covers the clean shutdown.

import (
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// A negative lifetime is refused at startup: every lease would expire as it was issued.
func TestEphemeralRejectsNegativeValues(t *testing.T) {
	t.Parallel()
	_, err := tower.New(config.TowerConfig{
		Listen:    "127.0.0.1:0",
		Database:  t.TempDir() + "/tower.db",
		Ephemeral: config.Duration(-5 * time.Minute),
	})
	if err == nil {
		t.Fatal("a negative ephemeral was accepted; every lease would expire before it could be renewed")
	}
	if !strings.Contains(err.Error(), "ephemeral") {
		t.Fatalf("error = %v, want it to name the setting at fault", err)
	}
}

// Zero is accepted: it is the documented way to turn reaping off.
func TestEphemeralZeroIsAccepted(t *testing.T) {
	t.Parallel()
	if _, err := tower.New(config.TowerConfig{
		Listen:    "127.0.0.1:0",
		Database:  t.TempDir() + "/tower.db",
		Ephemeral: 0,
	}); err != nil {
		t.Fatalf("ephemeral of 0 was rejected: %v", err)
	}
}
