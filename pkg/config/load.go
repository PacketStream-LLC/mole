package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

// Where configuration is looked for.
//
// Each role has its own file so their schemas stay separated, and each file is searched
// for in three places, nearest first:
//
//  1. the working directory, for a checkout or a release tarball run in place
//  2. the user's config directory, for a person's own tool
//  3. /etc/mole, for a daemon
//
// The order runs from most specific to least, which is the conventional shape and the
// one that makes an override obvious: a file sitting next to the binary is plainly
// meant for this run, and nothing further away can quietly win over it.
//
// All three exist because the same binary is run all three ways. `mole` on a laptop is a
// person's tool, and its credentials already live in the user config directory --
// reading its configuration from /etc while writing session.json to ~/.config would be
// a split an operator has to learn rather than guess. Run as a daemon it has no business
// in anybody's home directory, and /etc/mole is where a package or an image puts it.
//
// There is deliberately no attempt to DETECT which case applies. Daemon-ness is not
// portably knowable -- a process cannot reliably tell whether it was started by systemd,
// a container entrypoint or a shell -- and guessing wrong would silently read the wrong
// file. The search order answers it instead: a daemon has no file in its working
// directory and typically no home directory, so it falls through to the system path on
// its own.
const (
	// LocalConfigDir is the working directory: a config file sitting right here.
	//
	// It is "." rather than the binary's own directory, because the binary may be on a
	// PATH shared by several deployments while the working directory is this run's.
	LocalConfigDir = "."
	// SystemConfigDir is where a daemon's configuration lives.
	SystemConfigDir = "/etc/mole"
	// ConfigDirEnv overrides the search entirely, for a deployment that keeps its
	// configuration somewhere else. It names a DIRECTORY, and the role's own filename
	// is appended, so one variable serves every role.
	ConfigDirEnv = "MOLE_CONFIG_DIR"
)

// Config file names, one per role.
const (
	ClientConfigFile = "client.json"
	ServerConfigFile = "server.json"
	TowerConfigFile  = "tower.json"
)

// Legacy single-path names, kept because they appear in help text and deployment
// documentation. They are the SYSTEM path only; use ConfigPaths to honour the user
// directory as well.
const (
	DefaultClientConfigPath = SystemConfigDir + "/" + ClientConfigFile
	DefaultServerConfigPath = SystemConfigDir + "/" + ServerConfigFile
	DefaultTowerConfigPath  = SystemConfigDir + "/" + TowerConfigFile
)

// UserConfigDir returns the per-user configuration directory, honouring
// XDG_CONFIG_HOME. It is the same directory the CLI stores credentials in, so a
// client's configuration and its session sit together.
func UserConfigDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); dir != "" {
		return filepath.Join(dir, "mole"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "mole"), nil
}

// RuntimeDir returns the directory for this agent's RUNTIME state -- the things that
// exist only while it is running, which for mole means the Unix sockets an export
// directory is made of.
//
// It is deliberately not the config directory. A socket is not configuration: it is
// meaningless once the process that bound it is gone, and a stale one left behind is an
// address that answers nothing. Both locations below are cleared by the system on
// reboot, which is the property that matters.
//
// XDG_RUNTIME_DIR first, for an agent running as a person: it is the per-user, per-boot
// directory the desktop specification already reserves for exactly this, and it is
// mode 0700 and owned by that user. Failing that, /run/mole, which is where a system
// daemon's sockets belong -- and where this deployment already puts them, since
// deploy/test/nginx.conf proxies to /run/mole/web.sock.
//
// There is no fallback to a home directory or the working directory. A socket under
// either would outlive the process that bound it and be picked up by the next boot as
// a stale file, and a daemon has no home directory to use anyway.
func RuntimeDir() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, "mole")
	}
	return SystemRuntimeDir
}

// SystemRuntimeDir is where a daemon's runtime sockets live.
const SystemRuntimeDir = "/run/mole"

// ConfigPaths returns the paths to try for a role's config file, best first.
//
// MOLE_CONFIG_DIR replaces the search rather than extending it: a deployment that says
// where its configuration lives should not have another location silently consulted
// when the file is missing.
func ConfigPaths(filename string) []string {
	if dir := strings.TrimSpace(os.Getenv(ConfigDirEnv)); dir != "" {
		return []string{filepath.Join(dir, filename)}
	}
	// Nearest first: the working directory, then the user's, then the system's.
	paths := []string{filepath.Join(LocalConfigDir, filename)}
	if dir, err := UserConfigDir(); err == nil && dir != "" {
		paths = append(paths, filepath.Join(dir, filename))
	}
	return append(paths, filepath.Join(SystemConfigDir, filename))
}

// ConfigPathsFor is ConfigPaths for a role's conventional filename.
func ClientConfigPaths() []string { return ConfigPaths(ClientConfigFile) }
func ServerConfigPaths() []string { return ConfigPaths(ServerConfigFile) }
func TowerConfigPaths() []string  { return ConfigPaths(TowerConfigFile) }

// ConfigPathHelp renders the search path for a --config flag's help text, so the help
// says where the file is actually looked for rather than naming one location. An
// operator debugging a setting that "has no effect" is usually reading the wrong file.
//
// The working-directory candidate is shown as "./name" rather than the bare "name"
// filepath.Join produces, because a bare filename in help text reads as the name of a
// file rather than as a place it is looked for.
func ConfigPathHelp(filename string) string {
	paths := ConfigPaths(filename)
	shown := make([]string, 0, len(paths))
	for _, p := range paths {
		if !strings.ContainsRune(p, filepath.Separator) {
			p = "." + string(filepath.Separator) + p
		}
		shown = append(shown, p)
	}
	if len(shown) == 1 {
		return "path to JSON config file (default: " + shown[0] + " if present)"
	}
	return "path to JSON config file (default: the first of " +
		strings.Join(shown, ", ") + " that exists)"
}

// LoadRole loads configuration for a role with layered precedence:
//
//  1. defaults already present in dst,
//  2. a JSON file, then
//  3. environment variable overrides (always applied last).
//
// File selection: when explicitPath is non-empty (the user passed --config) it
// MUST exist, otherwise an error is returned -- naming a file that is not there is a
// mistake worth reporting, not something to silently fall back from. When it is empty
// the first existing candidate is loaded, and none existing is fine: a run configured
// entirely by flags and environment is a normal way to work.
//
// Exactly one file is read. Merging several would make the effective configuration
// depend on which fields each happened to set, which is far harder to reason about
// than "this file won".
func LoadRole(explicitPath string, candidates []string, dst any) error {
	path := explicitPath
	if path == "" {
		for _, candidate := range candidates {
			if candidate != "" && fileExists(candidate) {
				path = candidate
				break
			}
		}
	}
	if path != "" {
		if err := readFileInto(path, dst); err != nil {
			return err
		}
	}
	applyEnv(reflect.ValueOf(dst).Elem())
	return nil
}

// readFileInto reads a JSON config file into dst.
func readFileInto(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("parse config file: %w", err)
	}
	return nil
}

// fileExists reports whether path exists and is a regular file (or at least not
// a directory).
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// applyEnv walks the struct fields and overrides values from environment
// variables declared via the `env` tag. A tag of "-" or empty is skipped.
func applyEnv(v reflect.Value) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		fv := v.Field(i)

		// Recurse into nested structs (but not into slices/maps).
		if fv.Kind() == reflect.Struct {
			applyEnv(fv)
			continue
		}

		tag := field.Tag.Get("env")
		if tag == "" || tag == "-" {
			continue
		}
		raw, ok := os.LookupEnv(tag)
		if !ok {
			continue
		}
		setField(fv, raw)
	}
}

func setField(fv reflect.Value, raw string) {
	if !fv.CanSet() {
		return
	}

	// Duration BEFORE the integer cases, which it would otherwise fall into: its
	// underlying kind is int64, so "30m" would fail to parse as a number and be
	// dropped without a word. An operator reads that as the variable having no
	// effect, which is the hardest kind of configuration bug to see.
	if fv.Type() == reflect.TypeOf(Duration(0)) {
		if d, err := ParseDuration(raw); err == nil {
			fv.Set(reflect.ValueOf(d))
		}
		return
	}

	// A *bool is a setting whose unset value means something of its own (see
	// ServerConfig.AllowIngress), so only an explicit value fills it.
	if fv.Kind() == reflect.Pointer && fv.Type().Elem().Kind() == reflect.Bool {
		if b, err := strconv.ParseBool(raw); err == nil {
			fv.Set(reflect.ValueOf(&b))
		}
		return
	}

	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		if b, err := strconv.ParseBool(raw); err == nil {
			fv.SetBool(b)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			fv.SetInt(n)
		}
	case reflect.Slice:
		// Only []string, and only comma-or-space separated. Without this a list-valued
		// field tagged for env would be silently ignored, which reads as "the variable
		// had no effect" -- worse than not supporting it at all.
		if fv.Type().Elem().Kind() != reflect.String {
			return
		}
		fields := strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t'
		})
		out := make([]string, 0, len(fields))
		for _, f := range fields {
			if f != "" {
				out = append(out, f)
			}
		}
		fv.Set(reflect.ValueOf(out))
	}
}
