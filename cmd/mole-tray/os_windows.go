package main

import (
	_ "embed"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed icon.ico
var icon []byte

const (
	autostartSupported = true
	runKey             = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue           = "Mole"
)

// hideWindow keeps a console from flashing: the tray has none for a child to share.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// shortcut: Windows has no SIGTERM, so the daemon is killed and the tower sees the connection drop; a console control event when a clean leave matters.
func stopProcess(p *os.Process) { _ = p.Kill() }

func openURL(url string) error {
	// Not hidden: rundll32 would hand SW_HIDE on to the browser it starts.
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	return cmd.Start()
}

// signIn opens a console running `mole login`: a password or a choice has to be typed,
// and a tray menu has nowhere to type.
// shortcut: the console stays open after sign-in (/k keeps a failure readable); a window of its own driving `login --ask-json` when that grates.
func signIn(cli, tower string) error {
	line := `/k ""` + cli + `" login`
	// Inside cmd's quotes only these two still mean something.
	if tower != "" && !strings.ContainsAny(tower, `"%`) {
		line += ` --tower "` + tower + `"`
	}
	args, err := windows.UTF16PtrFromString(line + `"`)
	if err != nil {
		return err
	}
	// Not os/exec: it hands the child NUL for its three streams, and login could not be typed into.
	return windows.ShellExecute(0, nil, windows.StringToUTF16Ptr("cmd.exe"), args, nil, windows.SW_SHOWNORMAL)
}

func autostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

func setAutostart(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		return k.DeleteValue(runValue)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(runValue, `"`+exe+`"`)
}
