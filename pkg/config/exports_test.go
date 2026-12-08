package config

// Naming an export directory is what enables exporting.

import "testing"

func TestClientExportsEnabled(t *testing.T) {
	cases := []struct {
		name string
		cfg  ClientConfig
		want bool
	}{
		{"neither", ClientConfig{}, false},
		{"a directory alone is a request for exports", ClientConfig{ExportDir: "./tunnels"}, true},
		{"the flag alone uses the default directory", ClientConfig{AutoExport: true}, true},
		{"both", ClientConfig{AutoExport: true, ExportDir: "./tunnels"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.ExportsEnabled(); got != tc.want {
				t.Errorf("ExportsEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestServerExportsEnabled(t *testing.T) {
	cases := []struct {
		name string
		cfg  ServerConfig
		want bool
	}{
		{"neither", ServerConfig{}, false},
		{"a directory alone is a request for exports", ServerConfig{ExportDir: "/run/mole"}, true},
		{"the flag alone uses the default directory", ServerConfig{AutoExport: true}, true},
		{"both", ServerConfig{AutoExport: true, ExportDir: "/run/mole"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.ExportsEnabled(); got != tc.want {
				t.Errorf("ExportsEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}
