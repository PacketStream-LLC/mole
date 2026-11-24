package e2e

// The tower's ephemeral lifetime: how long a client living on a lease survives without
// renewing it.
//
// This is the TOWER side of ephemerality. e2e_ephemeral_test.go covers the client side,
// where `--ephemeral` makes a client delete its own row on a clean shutdown. The two are
// not alternatives: a client that is killed, loses power or closes a laptop lid
// announces nothing, and this is the deadline that removes it anyway.

import (
	"strings"
	"testing"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/tower"
)

// A negative lifetime is refused at startup.
//
// It would put every lease in the past the moment it was issued, so ephemeral clients
// would be reaped as fast as they registered. That presents as clients which will not
// stay connected -- a very long way from the setting that caused it, which is why the
// error belongs next to the mistake.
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

// Zero is accepted, because it is the documented way to turn reaping off for a
// deployment that has decided to manage those rows itself. Rejecting it alongside
// negatives would remove the escape hatch the error message recommends.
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
