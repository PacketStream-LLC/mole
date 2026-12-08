package tower

import (
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/pkg/tower/webui"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/static"
)

// uiMount is the URL prefix of the admin UI. The SPA is built with it as its base
// (vite base and react-router basename), so it never competes with the API at the root.
const uiMount = "/ui"

// mountUI serves the embedded admin UI under /ui, and does nothing when the binary
// was built without it. It must be registered after every API route so the API
// matches first.
func (s *Server) mountUI(app *fiber.App) {
	if !webui.Enabled() {
		return
	}
	assets := webui.FS()
	shell := serveSPAShell(assets)

	// The static middleware applies one MaxAge to everything. The shell names
	// content-hashed bundles that are gone after an upgrade and must be revalidated, so
	// its paths are answered here before static sees them.
	app.Use(uiMount, func(c fiber.Ctx) error {
		if !isShellPath(c) {
			return c.Next()
		}
		return shell(c)
	})

	// fiber strips the prefix, so /ui/assets/x.js resolves to assets/x.js in the
	// embedded FS.
	app.Use(uiMount, static.New("", static.Config{
		FS: assets,
		// Vite content-hashes asset filenames, so those are safe to cache hard.
		MaxAge:          int((24 * time.Hour).Seconds()),
		NotFoundHandler: shell,
	}))
}

// isShellPath reports whether the request is for the SPA shell itself. Only GET and
// HEAD qualify, so a POST is not answered with an HTML page.
func isShellPath(c fiber.Ctx) bool {
	if m := c.Method(); m != fiber.MethodGet && m != fiber.MethodHead {
		return false
	}
	p := c.Path()
	return p == uiMount || p == uiMount+"/" || p == uiMount+"/index.html"
}

// serveSPAShell returns index.html for paths the static handler could not resolve.
// Those are normally client-side routes such as /ui/clients, so this is what makes
// deep links work.
func serveSPAShell(assets fs.FS) fiber.Handler {
	return func(c fiber.Ctx) error {
		// A miss under the asset directory is a missing file. Answering it with the shell
		// would make the browser parse HTML as JavaScript.
		if strings.HasPrefix(c.Path(), uiMount+"/assets/") {
			return fiber.ErrNotFound
		}
		shell, err := fs.ReadFile(assets, "index.html")
		if err != nil {
			return fiber.ErrNotFound
		}
		// The shell references content-hashed bundles, so a cached copy breaks after a deploy.
		c.Set(fiber.HeaderCacheControl, "no-cache")
		c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
		return c.Status(http.StatusOK).Send(shell)
	}
}
