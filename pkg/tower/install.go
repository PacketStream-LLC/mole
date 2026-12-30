package tower

import (
	"cmp"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/PacketStream-LLC/mole/pkg/release"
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

// installScript is scripts/install.sh with tower as its default and the releases it
// downloads from filled in, single-quoted for sh. The address can come from a Host header,
// so the quoting is what keeps it from being code.
func installScript(tower string) string {
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	return strings.NewReplacer(
		"\ndefault_tower=''\n", "\ndefault_tower="+q(tower)+"\n",
		"\ndownload_base=''\n", "\ndownload_base="+q(downloadBase())+"\n",
	).Replace(scripts.Install)
}

// installPowerShell does the same for scripts/install.ps1. PowerShell doubles a quote
// inside a single-quoted string, and takes the curly single quotes for quotes too.
func installPowerShell(tower string) string {
	q := func(v string) string {
		return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(v) + "'"
	}
	return strings.NewReplacer(
		"\n$defaultTower = ''\n", "\n$defaultTower = "+q(tower)+"\n",
		"\n$downloadBase = ''\n", "\n$downloadBase = "+q(downloadBase())+"\n",
	).Replace(scripts.InstallPS)
}

// downloadBase is where the latest release's files are, or empty for the scripts' own
// default, GitHub.
func downloadBase() string {
	if _, static := release.URL(); static {
		return release.LatestDownload()
	}
	return ""
}
