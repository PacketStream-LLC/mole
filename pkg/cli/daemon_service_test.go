//go:build linux || darwin

package cli

import (
	"strings"
	"testing"
)

func TestServiceFileQuotesItsArguments(t *testing.T) {
	t.Parallel()
	got := serviceFileForTest("mole", "/opt/my tools/mole", []string{"daemon", "--config", `/home/a b/"c"&<$x>.json`})
	for _, want := range serviceFileWantsForTest {
		if !strings.Contains(got, want) {
			t.Errorf("service file lacks %q:\n%s", want, got)
		}
	}
}
