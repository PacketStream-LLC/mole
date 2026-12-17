package config

import "testing"

// The relay quota is the one unsigned setting, and was ignored in the environment.
func TestRelayQuotaIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("MOLE_TOWER_TRAFFIC_RELAY_QUOTA_GIB", "500")
	cfg := DefaultTower()
	if err := LoadRole("", nil, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Traffic.RelayQuotaGiB != 500 {
		t.Fatalf("relay quota = %d GiB, want 500", cfg.Traffic.RelayQuotaGiB)
	}
}
