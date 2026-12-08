package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// AgentState is the identity the tower issued, persisted across restarts by clients
// and servers alike.
type AgentState struct {
	// ID is the client_id or server_id issued by the tower at registration.
	ID string `json:"id"`
}

// LoadState reads an AgentState from path. A missing file returns a zero state,
// meaning the agent must register.
func LoadState(path string) (AgentState, error) {
	var st AgentState
	if path == "" {
		return st, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, fmt.Errorf("read state file: %w", err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("parse state file: %w", err)
	}
	return st, nil
}

// SaveState writes an AgentState to path with owner-only permissions.
func SaveState(path string, st AgentState) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	// The default path is in the user's config directory, which may not exist on a
	// machine that never ran `mole login`.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write state file: %w", err)
	}
	return nil
}
