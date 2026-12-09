package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// On Linux the daemon is a systemd user service, kept running while its user is logged out
// by lingering.

func unitName(name string) string { return name + ".service" }

func unitPath(name string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", unitName(name))
}

func serviceWhat(name string) string { return "the systemd user service " + unitPath(name) }

func serviceLog(name string) string { return "journalctl --user -u " + name }

func serviceCheck() error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("the daemon runs as a systemd user service, and there is no systemd here; run it under whatever starts your programs instead")
	}
	if err := runTool("systemctl", "--user", "show-environment"); err != nil {
		return fmt.Errorf("the daemon runs as a systemd user service, but there is no systemd user session here (%v); log in normally (not through su), or run it under whatever starts your programs", err)
	}
	return nil
}

// unitText is the unit running exe with args, with this PATH.
func unitText(name, exe string, args []string, path string) string {
	// ExecStart expands $ and %, Environment only %.
	cmdline := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$")
	plain := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	line := []string{`"` + cmdline.Replace(exe) + `"`}
	for _, a := range args {
		line = append(line, `"`+cmdline.Replace(a)+`"`)
	}
	return fmt.Sprintf(`# Written by %[1]s daemon install, which writes it afresh; %[1]s daemon uninstall removes it.

[Unit]
Description=%[1]s daemon
After=network-online.target

[Service]
ExecStart=%[2]s
Environment="PATH=%[3]s"
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`, name, strings.Join(line, " "), plain.Replace(path))
}

func serviceStart(name, exe string, args []string) ([]string, error) {
	p := unitPath(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, []byte(unitText(name, exe, args, os.Getenv("PATH"))), 0o644); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", unitName(name)}, {"restart", unitName(name)}} {
		if err := runTool("systemctl", append([]string{"--user"}, args...)...); err != nil {
			return nil, err
		}
	}
	// Without lingering, the user's services stop when they log out and wait for a login after a reboot.
	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	out, _ := exec.Command("loginctl", "show-user", u.Username, "--property=Linger", "--value").Output()
	if strings.TrimSpace(string(out)) == "yes" {
		return nil, nil
	}
	if err := runTool("loginctl", "enable-linger"); err != nil {
		return []string{fmt.Sprintf("It runs while you are logged in. To keep it running when you are not, and start it at boot: sudo loginctl enable-linger %s (%v)", u.Username, err)}, nil
	}
	return []string{"Lingering is on for " + u.Username + ", so it keeps running when you log out and starts at boot."}, nil
}

func serviceRemove(name string) (bool, error) {
	if _, err := os.Stat(unitPath(name)); err != nil {
		return false, nil
	}
	// Stopping or disabling a unit that is neither is not a failure.
	_ = runTool("systemctl", "--user", "disable", "--now", unitName(name))
	if err := os.Remove(unitPath(name)); err != nil {
		return false, err
	}
	_ = runTool("systemctl", "--user", "reset-failed", unitName(name))
	return true, runTool("systemctl", "--user", "daemon-reload")
}
