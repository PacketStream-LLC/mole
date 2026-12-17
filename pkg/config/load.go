package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
)

// Each role has its own config file, searched for nearest first: the working
// directory, the user's config directory, then /etc/mole. A daemon has no file in the
// first two and falls through to the system path.
const (
	// LocalConfigDir is the working directory rather than the binary's, which may be
	// on a PATH shared by several deployments.
	LocalConfigDir = "."
	// SystemConfigDir is where a daemon's configuration lives.
	SystemConfigDir = "/etc/mole"
	// ConfigDirEnv names a directory that replaces the search. The role's filename is
	// appended.
	ConfigDirEnv = "MOLE_CONFIG_DIR"
)

// Config file names, one per role.
const (
	ClientConfigFile = "client.json"
	ServerConfigFile = "server.json"
	TowerConfigFile  = "tower.json"
)

// Single-path names for help text and documentation. They are the system path only;
// ConfigPaths also honours the user directory.
const (
	DefaultClientConfigPath = SystemConfigDir + "/" + ClientConfigFile
	DefaultServerConfigPath = SystemConfigDir + "/" + ServerConfigFile
	DefaultTowerConfigPath  = SystemConfigDir + "/" + TowerConfigFile
)

// UserConfigDir returns the per-user configuration directory, honouring
// XDG_CONFIG_HOME. The CLI stores credentials in the same directory.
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

// RuntimeDir returns the directory for Unix sockets: XDG_RUNTIME_DIR for a person,
// /run/mole for a daemon. Both are cleared on reboot, so no stale socket survives,
// which is why there is no fallback to a home or working directory. Windows has
// neither, so it gets a directory in the user's profile.
func RuntimeDir() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, "mole")
	}
	if runtime.GOOS == "windows" {
		// /run would be a folder at the drive root that every user can read, and modes
		// do not restrict there: the profile's ACL is what keeps the sockets private.
		if dir, err := os.UserCacheDir(); err == nil {
			return filepath.Join(dir, "mole", "run")
		}
	}
	return SystemRuntimeDir
}

// SystemRuntimeDir is where a daemon's runtime sockets live.
const SystemRuntimeDir = "/run/mole"

// ConfigPaths returns the paths to try for a role's config file, best first.
// MOLE_CONFIG_DIR replaces the search rather than extending it.
func ConfigPaths(filename string) []string {
	if dir := strings.TrimSpace(os.Getenv(ConfigDirEnv)); dir != "" {
		return []string{filepath.Join(dir, filename)}
	}
	paths := []string{filepath.Join(LocalConfigDir, filename)}
	if dir, err := UserConfigDir(); err == nil && dir != "" {
		paths = append(paths, filepath.Join(dir, filename))
	}
	return append(paths, filepath.Join(SystemConfigDir, filename))
}

// ClientConfigPaths, ServerConfigPaths and TowerConfigPaths are ConfigPaths for each
// role's filename.
func ClientConfigPaths() []string { return ConfigPaths(ClientConfigFile) }
func ServerConfigPaths() []string { return ConfigPaths(ServerConfigFile) }
func TowerConfigPaths() []string  { return ConfigPaths(TowerConfigFile) }

// ConfigPathHelp renders the search path for a --config flag's help text. The
// working-directory candidate is shown as "./name" so it reads as a place.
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

// LoadRole fills dst from a JSON file and then from environment variables, which
// win. An explicitPath must exist. Without one the first existing candidate is read,
// and none existing is fine. One file is read, never several merged.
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

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// applyEnv overrides fields from the environment variables named in their `env` tags.
func applyEnv(v reflect.Value) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		fv := v.Field(i)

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

	// Duration before the integer cases: its kind is int64, so "30m" would fail to parse
	// as a number and be dropped silently.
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
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if n, err := strconv.ParseUint(raw, 10, 64); err == nil {
			fv.SetUint(n)
		}
	case reflect.Slice:
		// Only []string, comma or space separated.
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
