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

// uiMount is the URL prefix the admin UI is served under. The SPA is built with
// this as its base (vite base + react-router basename), so assets and client routes
// all live beneath it, keeping the UI in one namespace that never competes with the
// API at the root.
const uiMount = "/ui"

// mountUI serves the embedded admin UI under /ui. It is a no-op when the binary was
// built without the UI (the default), which keeps an API-only tower API-only.
//
// It must be registered LAST, after every API route, so fiber matches the API first
// and the UI only answers what the API did not claim.
func (s *Server) mountUI(app *fiber.App) {
	if !webui.Enabled() {
		return
	}
	assets := webui.FS()
	shell := serveSPAShell(assets)

	// The static middleware applies one MaxAge to everything it serves. That is
	// correct for content-hashed assets and wrong for the shell, which must be
	// revalidated: a cached shell outlives the exact bundle filenames it names,
	// so after an upgrade a browser holding it requests assets that no longer
	// exist and the console comes up blank until the copy expires.
	//
	// So answer the shell's own paths here, before static can serve them with a
	// long MaxAge, and let the fallback's no-cache apply to every route that
	// returns the shell.
	app.Use(uiMount, func(c fiber.Ctx) error {
		if !isShellPath(c) {
			return c.Next()
		}
		return shell(c)
	})

	// Mounted under uiMount: fiber strips the prefix, so a request for
	// /ui/assets/x.js resolves to assets/x.js in the embedded FS.
	app.Use(uiMount, static.New("", static.Config{
		FS: assets,
		// Vite content-hashes asset filenames, so those are safe to cache hard.
		MaxAge:          int((24 * time.Hour).Seconds()),
		NotFoundHandler: shell,
	}))
}

// isShellPath reports whether a request should be answered with the SPA shell
// directly rather than by a static lookup. Only safe methods qualify, so a POST
// still falls through instead of being answered with an HTML page. Paths here are
// already relative to the /ui mount, so the mount root is "" or "/".
func isShellPath(c fiber.Ctx) bool {
	if m := c.Method(); m != fiber.MethodGet && m != fiber.MethodHead {
		return false
	}
	p := c.Path()
	return p == uiMount || p == uiMount+"/" || p == uiMount+"/index.html"
}

// serveSPAShell returns index.html for paths the static handler could not resolve.
// A miss under the UI is normally a client-side route such as /ui/clients rather than
// a missing file, and react-router resolves it in the browser, so serving the
// shell is what makes deep links work on a fresh page load.
func serveSPAShell(assets fs.FS) fiber.Handler {
	return func(c fiber.Ctx) error {
		// A miss under the asset directory is a genuinely missing file, never a
		// client-side route. Answering it with the shell would turn a broken
		// deploy into a script that "loads" but parses HTML as JavaScript, which
		// is far harder to diagnose than a 404.
		if strings.HasPrefix(c.Path(), uiMount+"/assets/") {
			return fiber.ErrNotFound
		}
		shell, err := fs.ReadFile(assets, "index.html")
		if err != nil {
			return fiber.ErrNotFound
		}
		// The shell must not be cached: it references content-hashed bundles, so
		// a stale copy would point at assets that no longer exist after a deploy.
		c.Set(fiber.HeaderCacheControl, "no-cache")
		c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
		return c.Status(http.StatusOK).Send(shell)
	}
}
