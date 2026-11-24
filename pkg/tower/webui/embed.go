//go:build embedui

package webui

import (
	"embed"
	"io/fs"
)

// dist holds the output of `npm run build` in web/, copied here by
// scripts/build-ui. The all: prefix is required so Vite's assets/ directory is
// included: plain embed skips files beginning with _ or ., which Vite does emit.
//
//go:embed all:dist
var dist embed.FS

// enabled reports whether real UI assets were staged before this binary was built.
//
// The build tag alone is not enough to answer that. The embed directory always
// contains a committed placeholder so the tagged build can compile in a fresh
// clone, which means a tagged binary may still carry no UI. Probing for index.html
// distinguishes the two, so forgetting scripts/build-ui yields an API-only tower
// instead of a UI that 404s its own assets.
var enabled = func() bool {
	_, err := fs.Stat(dist, "dist/index.html")
	return err == nil
}()

// assets strips the "dist" prefix so index.html sits at the FS root, which is
// what the static handler and the SPA fallback expect to find.
func assets() fs.FS {
	if !enabled {
		return nil
	}
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// Unreachable: the directory is embedded above, so the subtree exists.
		panic("webui: embedded dist subtree missing: " + err.Error())
	}
	return sub
}
