package config

import (
	"path/filepath"
	"testing"
)

// A state file whose directory does not exist yet is still written, as on a machine
// that never ran `mole login`.
func TestSaveStateCreatesItsDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "mole", "client.state.json")
	if err := SaveState(path, AgentState{ID: "client-1"}); err != nil {
		t.Fatalf("save state: %v", err)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.ID != "client-1" {
		t.Fatalf("id = %q, want client-1", st.ID)
	}
}
