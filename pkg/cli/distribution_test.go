package cli

import (
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/config"
)

// A distribution's default tower applies when the user named none, and only then.
func TestSetDefaultTowerURL(t *testing.T) {
	t.Cleanup(func() { defaultTowerURL = "" })
	SetDefaultTowerURL("https://tower.example.com")

	cfg := config.DefaultClient()
	applyDefaultTowerURL(&cfg)
	if cfg.TowerURL != "https://tower.example.com" {
		t.Fatalf("tower URL = %q, want the distribution's default", cfg.TowerURL)
	}

	cfg.TowerURL = "https://chosen.example.com"
	applyDefaultTowerURL(&cfg)
	if cfg.TowerURL != "https://chosen.example.com" {
		t.Fatalf("tower URL = %q, the user's choice was overwritten", cfg.TowerURL)
	}
}

// A distribution's login input asks for the input in its own words.
func TestAddLoginInputPrompt(t *testing.T) {
	saved := loginInputFlags
	t.Cleanup(func() { loginInputFlags = saved })
	AddLoginInput(LoginInput{Flag: "project", Input: "project", Usage: "project", Prompt: "Pick a project"})

	inputs := promptInputs(requireInputs([]protocol.AuthRequestInput{{
		Header: "X-Project-Id", Name: "project", Label: "Project", Description: "from the tower",
	}}), loginInputFlags)
	if got := inputs[0].Description; got != "Pick a project" {
		t.Fatalf("project prompt = %q", got)
	}
}
