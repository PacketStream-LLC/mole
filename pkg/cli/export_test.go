package cli

import "testing"

func TestExportNeedsOneAddress(t *testing.T) {
	for _, c := range []struct {
		uds, tcp, udp string
		ok            bool
	}{
		{"", "", "", false}, // also what an unset variable gives
		{"", "127.0.0.1:1", "", true},
		{"", "", "127.0.0.1:1", true},
		{"/s", "127.0.0.1:1", "", false},
	} {
		if err := oneListener(c.uds, c.tcp, c.udp); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
