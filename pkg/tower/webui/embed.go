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

// enabled reports whether real UI assets were staged before this build. The embed
// directory always holds a committed placeholder so a tagged build compiles in a
// fresh clone, so the tag alone does not say; index.html does.
var enabled = func() bool {
	_, err := fs.Stat(dist, "dist/index.html")
	return err == nil
}()

// assets strips the "dist" prefix so index.html sits at the FS root.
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
