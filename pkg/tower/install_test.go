package tower

import (
	"strings"
	"testing"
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
