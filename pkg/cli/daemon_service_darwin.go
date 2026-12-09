package cli

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// On macOS the daemon is a launchd agent: it starts when its user logs in and runs while
// they are.

func serviceLabel(name string) string { return "stream.packet." + name + ".daemon" }

func agentPath(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", serviceLabel(name)+".plist")
}

func serviceLog(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", name+".log")
}

func serviceWhat(name string) string { return "the launchd agent " + agentPath(name) }

// launchdTarget is the agent in the logged-in user's launchd domain.
func launchdDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func serviceCheck() error {
	if _, err := exec.LookPath("launchctl"); err != nil {
		return errors.New("the daemon runs as a launchd agent, and launchctl is not here")
	}
	return nil
}

// agentText is the agent running exe with args, with this PATH, in home, logging to log.
func agentText(name, exe string, args []string, path, home, log string) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var program strings.Builder
	for _, a := range append([]string{exe}, args...) {
		program.WriteString("\n    <string>" + esc(a) + "</string>")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by %[1]s daemon install, which writes it afresh; %[1]s daemon uninstall removes it. -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%[2]s</string>
  <key>ProgramArguments</key>
  <array>%[3]s
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>%[4]s</string>
  </dict>
  <key>WorkingDirectory</key>
  <string>%[5]s</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>5</integer>
  <key>StandardOutPath</key>
  <string>%[6]s</string>
  <key>StandardErrorPath</key>
  <string>%[6]s</string>
</dict>
</plist>
`, esc(name), esc(serviceLabel(name)), program.String(), esc(path), esc(home), esc(log))
}

func serviceStart(name, exe string, args []string) ([]string, error) {
	p, log := agentPath(name), serviceLog(name)
	home, _ := os.UserHomeDir()
	for _, dir := range []string{filepath.Dir(p), filepath.Dir(log)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	// Booting out what is not loaded is not a failure here.
	_ = runTool("launchctl", "bootout", launchdDomain()+"/"+serviceLabel(name))
	if err := os.WriteFile(p, []byte(agentText(name, exe, args, os.Getenv("PATH"), home, log)), 0o644); err != nil {
		return nil, err
	}
	// An agent turned off by launchctl disable stays off through a bootstrap.
	_ = runTool("launchctl", "enable", launchdDomain()+"/"+serviceLabel(name))
	// launchd may still be letting go of the one just booted out.
	var err error
	for range 10 {
		if err = runTool("launchctl", "bootstrap", launchdDomain(), p); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return nil, fmt.Errorf("%w (launchd agents need you logged in to this Mac; over SSH alone there is no session to run in)", err)
	}
	return []string{"It starts whenever you log in to this Mac, and runs while you are logged in."}, nil
}

func serviceRemove(name string) (bool, error) {
	_ = runTool("launchctl", "bootout", launchdDomain()+"/"+serviceLabel(name))
	if err := os.Remove(agentPath(name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
