// Package webui carries the built admin UI the tower serves. Embedding is behind
// the `embedui` build tag because web/dist is a build artifact and is not
// committed: run scripts/build-ui, then go build -tags embedui.
package webui

import "io/fs"

// override is the UI a distribution supplies in place of the embedded one.
var override fs.FS

// Override makes the tower serve ui, a built admin UI with index.html at its root,
// instead of the one embedded here. A distribution that depends on this module cannot
// stage assets into it, so it embeds its own build and calls this from an init.
func Override(ui fs.FS) { override = ui }

// Enabled reports whether this binary carries an admin UI, embedded or supplied by
// a distribution.
func Enabled() bool { return override != nil || enabled }

// FS returns the root of the built UI assets, with index.html at the top level, or
// nil when the binary carries no UI.
func FS() fs.FS {
	if override != nil {
		return override
	}
	return assets()
}
