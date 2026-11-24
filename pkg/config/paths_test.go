package config

// Where configuration is looked for.
//
// The same binary runs as a person's tool and as a daemon, so a role's config file is
// searched for in the user directory and then the system one. These pin the order and
// the override, because getting it wrong means silently reading the wrong file -- which
// looks like a setting having no effect.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Nearest first: working directory, then the user's, then the system's. The order is
// the whole behaviour, so it is pinned rather than assumed.
func TestConfigPathsSearchNearestFirst(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv(ConfigDirEnv, "")

	paths := ConfigPaths(ClientConfigFile)
	want := []string{
		filepath.Join(LocalConfigDir, ClientConfigFile),
		filepath.Join(home, "mole", ClientConfigFile),
		filepath.Join(SystemConfigDir, ClientConfigFile),
	}
	if len(paths) != len(want) {
		t.Fatalf("got %d candidates (%v), want %d (%v)", len(paths), paths, len(want), want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("candidate %d = %q, want %q", i, paths[i], want[i])
		}
	}
}

// A config file in the working directory wins, so a checkout or an unpacked release can
// be run in place without touching the home or system directories.
func TestLocalDirectoryWinsOverUserAndSystem(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(ConfigDirEnv, "")

	if err := os.WriteFile(filepath.Join(dir, ClientConfigFile),
		[]byte(`{"name":"from-working-dir"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultClient()
	if err := LoadRole("", ClientConfigPaths(), &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Name != "from-working-dir" {
		t.Fatalf("name = %q, want the working directory's file to win", cfg.Name)
	}
}

// A daemon's configuration lives in /etc/mole, and that is reachable without any
// user directory at all.
func TestSystemPathIsAlwaysACandidate(t *testing.T) {
	t.Setenv(ConfigDirEnv, "")
	// No XDG_CONFIG_HOME and no home directory: what a daemon typically looks like.
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Chdir(t.TempDir())

	paths := ConfigPaths(TowerConfigFile)
	want := filepath.Join(SystemConfigDir, TowerConfigFile)
	if len(paths) == 0 || paths[len(paths)-1] != want {
		t.Fatalf("candidates = %v, want %q to be present", paths, want)
	}
}

// MOLE_CONFIG_DIR REPLACES the search. A deployment that says where its configuration
// lives should not have another location quietly consulted when the file is absent.
func TestConfigDirEnvReplacesTheSearch(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	t.Setenv(ConfigDirEnv, dir)

	paths := ConfigPaths(ServerConfigFile)
	if len(paths) != 1 {
		t.Fatalf("candidates = %v, want only the configured directory", paths)
	}
	if want := filepath.Join(dir, ServerConfigFile); paths[0] != want {
		t.Errorf("candidate = %q, want %q", paths[0], want)
	}
}

// The user file wins when both exist, so a person's own settings are not overridden by
// whatever a package dropped in /etc.
func TestLoadRoleReadsTheFirstExistingCandidate(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.json")
	second := filepath.Join(dir, "second.json")
	if err := os.WriteFile(first, []byte(`{"name":"from-first"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte(`{"name":"from-second"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultClient()
	if err := LoadRole("", []string{first, second}, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Name != "from-first" {
		t.Fatalf("name = %q, want the first candidate to win", cfg.Name)
	}
}

// A missing earlier candidate falls through, which is what lets a daemon with no user
// config still read the system one.
func TestLoadRoleFallsThroughToALaterCandidate(t *testing.T) {
	dir := t.TempDir()
	absent := filepath.Join(dir, "absent.json")
	present := filepath.Join(dir, "present.json")
	if err := os.WriteFile(present, []byte(`{"name":"from-system"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultClient()
	if err := LoadRole("", []string{absent, present}, &cfg); err != nil {
		t.Fatalf("LoadRole: %v", err)
	}
	if cfg.Name != "from-system" {
		t.Fatalf("name = %q, want the later candidate that exists", cfg.Name)
	}
}

// An explicit --config must not fall back. Naming a file that is not there is a
// mistake to report, not something to silently paper over with another file.
func TestExplicitPathDoesNotFallBack(t *testing.T) {
	dir := t.TempDir()
	fallback := filepath.Join(dir, "fallback.json")
	if err := os.WriteFile(fallback, []byte(`{"name":"fallback"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultClient()
	err := LoadRole(filepath.Join(dir, "nope.json"), []string{fallback}, &cfg)
	if err == nil {
		t.Fatal("an explicit config path that does not exist must be an error")
	}
	if cfg.Name == "fallback" {
		t.Error("an explicit missing path silently fell back to a candidate")
	}
}

// The help text must name where the file is actually looked for, or an operator debugging
// a config that "does not apply" is reading a lie.
func TestConfigPathHelpNamesTheSearchPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(ConfigDirEnv, "")

	help := ConfigPathHelp(ClientConfigFile)
	if !strings.Contains(help, SystemConfigDir) {
		t.Errorf("help does not mention the system directory: %q", help)
	}
	for _, p := range ConfigPaths(ClientConfigFile) {
		if !strings.Contains(help, p) {
			t.Errorf("help omits candidate %q: %q", p, help)
		}
	}
	// The working-directory candidate must read as a location, not as a bare filename.
	if !strings.Contains(help, "."+string(filepath.Separator)+ClientConfigFile) {
		t.Errorf("help does not show the working directory as ./%s: %q", ClientConfigFile, help)
	}
}
