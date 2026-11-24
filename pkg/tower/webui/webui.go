// Package webui carries the built admin UI assets that the tower serves.
//
// The assets are embedded at COMPILE time, so a tower binary is self-contained:
// there is no directory to ship next to it and no path to configure.
//
// Embedding is gated behind the `embedui` build tag because web/dist is a build
// artifact and is not committed. An unconditional //go:embed would make a fresh
// clone fail to compile until someone had run npm, which would break `go build
// ./...` for anyone who only cares about the Go code. So:
//
//	go build ./...                  # no UI, API-only tower (default)
//	scripts/build-ui                # produce the assets, then:
//	go build -tags embedui ./...    # UI embedded in the binary
//
// The tower serves the UI when it is present and stays API-only when it is not;
// see Enabled.
package webui

import "io/fs"

// override is the UI a distribution supplies in place of the embedded one.
var override fs.FS

// Override makes the tower serve ui, a built admin UI with index.html at its root,
// instead of the one embedded here. A distribution that depends on this module cannot
// stage assets into it, so it embeds its own build and calls this from an init.
func Override(ui fs.FS) { override = ui }

// Enabled reports whether this binary carries an admin UI: one embedded at build
// time, or one a distribution supplied. The tower uses it to decide whether to mount
// the UI routes at all.
func Enabled() bool { return override != nil || enabled }

// FS returns the root of the built UI assets, with index.html at the top level.
// It returns nil when the binary carries no UI, so callers must check Enabled
// first.
func FS() fs.FS {
	if override != nil {
		return override
	}
	return assets()
}
