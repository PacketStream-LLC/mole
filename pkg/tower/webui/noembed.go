//go:build !embedui

package webui

import "io/fs"

// The default build embeds no UI, so `go build ./...` works in a clone that has
// never run npm. `-tags embedui` builds it in.

var enabled = false

func assets() fs.FS { return nil }
