//go:build !windows && (!darwin || cgo)

package main

import (
	_ "embed"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

//go:embed icon.png
var icon []byte

// Only Windows has the item: elsewhere `mole daemon install` is what starts at login.
const autostartSupported = false

func autostartEnabled() bool  { return false }
func setAutostart(bool) error { return nil }

func hideWindow(*exec.Cmd) {}

func stopProcess(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

func openURL(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// signIn opens a terminal running `mole login`: a password or a choice has to be typed,
// and a tray menu has nowhere to type.
// shortcut: x-terminal-emulator is Debian's name for it, and macOS has the Mac app; the desktop's own terminal when another distribution is packaged for.
func signIn(cli, tower string) error {
	// The shell keeps the window when login fails, so its reason can be read.
	args := []string{"-e", "sh", "-c", `"$@" || { echo; echo "Press Enter to close"; read _; }`, "sh", cli, "login"}
	if tower != "" {
		args = append(args, "--tower", tower)
	}
	cmd := exec.Command("x-terminal-emulator", args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
