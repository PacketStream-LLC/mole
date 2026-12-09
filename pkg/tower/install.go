package tower

import (
	"cmp"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/PacketStream-LLC/mole/scripts"
)

// The install scripts are open to anyone, as the releases they download are. A tower not
// told its address signs the machine in at the one the script was fetched from.
func (s *Server) handleInstallScript(c fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, "text/x-shellscript; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.SendString(installScript(cmp.Or(s.cfg.ExternalURL, c.BaseURL())))
}

func (s *Server) handleInstallPowerShell(c fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, fiber.MIMETextPlainCharsetUTF8)
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.SendString(installPowerShell(cmp.Or(s.cfg.ExternalURL, c.BaseURL())))
}

// installScript is scripts/install.sh with tower as its default, single-quoted for sh. The
// address can come from a Host header, so the quoting is what keeps it from being code.
func installScript(tower string) string {
	quoted := "'" + strings.ReplaceAll(tower, "'", `'\''`) + "'"
	return strings.Replace(scripts.Install, "\ndefault_tower=''\n", "\ndefault_tower="+quoted+"\n", 1)
}

// installPowerShell does the same for scripts/install.ps1. PowerShell doubles a quote
// inside a single-quoted string, and takes the curly single quotes for quotes too.
func installPowerShell(tower string) string {
	quoted := "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(tower) + "'"
	return strings.Replace(scripts.InstallPS, "\n$defaultTower = ''\n", "\n$defaultTower = "+quoted+"\n", 1)
}
