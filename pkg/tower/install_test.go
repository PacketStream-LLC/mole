package tower

import (
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
)

func TestInstallScriptsCarryTheTowerAsData(t *testing.T) {
	t.Parallel()
	hostile := "https://tower.example.com';echo pwned;'"
	if got := installScript(hostile); !strings.Contains(got, `default_tower='https://tower.example.com'\'';echo pwned;'\'''`+"\n") {
		t.Error("install.sh: the tower address is not filled in as one quoted word")
	}
	if got := installPowerShell(hostile); !strings.Contains(got, "$defaultTower = 'https://tower.example.com'';echo pwned;'''\n") {
		t.Error("install.ps1: the tower address is not filled in as one quoted string")
	}
}

// A configured console wins over the tower's own, so a product can send people to its portal.
func TestConsoleURLPrefersTheConfiguredOne(t *testing.T) {
	s := &Server{cfg: config.TowerConfig{ConsoleURL: "https://portal.example.com"}}
	if got := *s.consoleURL(); got != "https://portal.example.com" {
		t.Fatalf("got %q", got)
	}
	if _, err := normalizeURL("console_url", "portal.example.com"); err == nil {
		t.Fatal("a console URL without a scheme should be refused")
	}
}
