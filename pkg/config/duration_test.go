package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A duration in a config file must be written the way an operator writes one
// everywhere else, so "30m" is the form that has to work.
func TestDurationParsesUnitSuffixedJSON(t *testing.T) {
	for _, tc := range []struct {
		text string
		want time.Duration
	}{
		{`"30m"`, 30 * time.Minute},
		{`"45s"`, 45 * time.Second},
		{`"2h"`, 2 * time.Hour},
		{`"1h30m"`, 90 * time.Minute},
		{`"0s"`, 0},
	} {
		var d Duration
		if err := json.Unmarshal([]byte(tc.text), &d); err != nil {
			t.Errorf("Unmarshal(%s): %v", tc.text, err)
			continue
		}
		if d.Duration() != tc.want {
			t.Errorf("Unmarshal(%s) = %s, want %s", tc.text, d, tc.want)
		}
	}
}

// A bare number must be REFUSED, not interpreted. 1800 means half an hour to the
// operator who wrote it and 1.8 microseconds to time.Duration, and a config that
// silently means a millionth of what it says is the bug this type exists to prevent.
func TestDurationRejectsBareNumber(t *testing.T) {
	var d Duration
	err := json.Unmarshal([]byte("1800"), &d)
	if err == nil {
		t.Fatalf("a bare number was accepted as %s; it must be rejected", d)
	}
	// The message has to name the fix, since the value looked perfectly reasonable.
	if !strings.Contains(err.Error(), "30m") {
		t.Errorf("error does not show the expected form: %v", err)
	}
}

// A typo must fail loudly at load, not fall back to zero: a zero timeout reads as
// "disabled", so a swallowed error would turn a typo into a silently changed policy.
func TestDurationRejectsGarbage(t *testing.T) {
	var d Duration
	if err := json.Unmarshal([]byte(`"30 minutes"`), &d); err == nil {
		t.Error("an unparseable duration was accepted")
	}
}

// Round tripping must be stable, so a file this package writes is one it can read.
func TestDurationRoundTrips(t *testing.T) {
	in := Duration(30 * time.Minute)
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(data) != `"30m0s"` {
		t.Errorf("Marshal = %s, want \"30m0s\"", data)
	}
	var out Duration
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if out != in {
		t.Errorf("round trip = %s, want %s", out, in)
	}
}

// The environment must accept the same form the file does. Duration's underlying kind
// is int64, so without explicit handling "30m" would fail to parse as a number and be
// dropped -- which an operator reads as the variable having no effect at all.
func TestEphemeralComesFromEnv(t *testing.T) {
	t.Setenv("MOLE_TOWER_EPHEMERAL", "45m")

	cfg := DefaultTower()
	if err := LoadRole("", nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Ephemeral.Duration() != 45*time.Minute {
		t.Errorf("Ephemeral = %s, want 45m", cfg.Ephemeral)
	}
}

// The same setting must be settable from a config file, so a deployment can ship one
// file instead of a long command line.
func TestEphemeralComesFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tower.json")
	if err := os.WriteFile(path, []byte(`{"ephemeral":"10m"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultTower()
	if err := LoadRole(path, nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Ephemeral.Duration() != 10*time.Minute {
		t.Errorf("Ephemeral = %s, want 10m", cfg.Ephemeral)
	}
}

// The environment must win over a file, as it does for every other setting. A
// container that sets the variable and also ships a config file is a normal shape, and
// the layering is what lets one deployment override the image's own default.
func TestEphemeralEnvOverridesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tower.json")
	if err := os.WriteFile(path, []byte(`{"ephemeral":"10m"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOLE_TOWER_EPHEMERAL", "90m")

	cfg := DefaultTower()
	if err := LoadRole(path, nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Ephemeral.Duration() != 90*time.Minute {
		t.Errorf("Ephemeral = %s, want the environment's 90m to win over the file's 10m", cfg.Ephemeral)
	}
}

// A tower that is not told otherwise must still reap. The alternative default is
// unbounded growth: one client row per browser tab that ever loaded the console.
func TestEphemeralDefaultsToThirtyMinutes(t *testing.T) {
	if got := DefaultTower().Ephemeral.Duration(); got != 30*time.Minute {
		t.Errorf("default Ephemeral = %s, want 30m", got)
	}
}

// Zero must survive a config file, because it is the documented way to turn reaping
// off. A default applied over it would make the escape hatch unusable.
func TestEphemeralZeroDisablesReaping(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tower.json")
	if err := os.WriteFile(path, []byte(`{"ephemeral":"0s"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultTower()
	if err := LoadRole(path, nil, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Ephemeral != 0 {
		t.Errorf("Ephemeral = %s, want 0", cfg.Ephemeral)
	}
}
