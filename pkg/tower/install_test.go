package tower

import (
	"strings"
	"testing"

	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/release"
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

// A distribution that publishes its releases elsewhere has the scripts download from there.
func TestInstallScriptsDownloadFromStaticReleases(t *testing.T) {
	if got := installScript("https://t.example"); !strings.Contains(got, "\ndownload_base=''\n") {
		t.Error("install.sh: GitHub releases should leave the script's default")
	}
	oldURL, oldStatic := release.URL()
	defer release.Set(oldURL, oldStatic)
	release.Set("https://dl.example/mole", true)
	if got := installScript("https://t.example"); !strings.Contains(got, "\ndownload_base='https://dl.example/mole/latest'\n") {
		t.Error("install.sh: the static releases are not filled in")
	}
	if got := installPowerShell("https://t.example"); !strings.Contains(got, "\n$downloadBase = 'https://dl.example/mole/latest'\n") {
		t.Error("install.ps1: the static releases are not filled in")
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
