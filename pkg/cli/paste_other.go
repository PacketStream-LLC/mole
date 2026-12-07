//go:build !unix

package cli

import "context"

// pasteReader is nil off Unix: reading the console without leaving a reader behind
// needs its own code there. shortcut: Windows waits for the redirect or --device; add
// a console reader when Windows users sign in from another device.
func pasteReader() func(context.Context) (string, error) { return nil }
