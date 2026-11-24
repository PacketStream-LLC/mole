package webui

import (
	"testing"
	"testing/fstest"
)

// A distribution's UI replaces whatever this binary embedded.
func TestOverride(t *testing.T) {
	t.Cleanup(func() { override = nil })
	ui := fstest.MapFS{"index.html": {Data: []byte("<html>")}}
	Override(ui)
	if !Enabled() {
		t.Fatal("a binary with an overriding UI reports none")
	}
	if _, err := FS().Open("index.html"); err != nil {
		t.Fatalf("the overriding UI is not served: %v", err)
	}
}
