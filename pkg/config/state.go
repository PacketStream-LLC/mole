package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// AgentState holds identity issued by the tower that an agent persists across
// restarts. The same struct is used for both client and server agents.
type AgentState struct {
	// ID is the client_id or server_id issued by the tower at registration.
	ID string `json:"id"`
}

// LoadState reads an AgentState from path. A missing file is not an error and
// returns a zero-value state, signalling that the agent must register.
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
	// The default path sits in the user's config directory, which does not exist on a
	// machine that never ran `mole login` -- a daemon started with a token, say.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write state file: %w", err)
	}
	return nil
}
