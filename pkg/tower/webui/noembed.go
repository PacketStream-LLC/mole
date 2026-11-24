//go:build !embedui

package webui

import "io/fs"

// This is the default build: no UI is embedded, so the tower serves its API only.
// Building the UI in requires `-tags embedui` (see the package comment), which
// keeps `go build ./...` working in a clone that has never run npm.

var enabled = false

func assets() fs.FS { return nil }
