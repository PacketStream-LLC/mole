//go:build !darwin || cgo

package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// identity is what `mole whoami --json` says.
type identity struct {
	Tower    string            `json:"tower"`
	Name     string            `json:"name"`
	Username string            `json:"username"`
	Console  string            `json:"console"`
	Inputs   map[string]string `json:"inputs"`
}

// tunnelRow is one of this machine's tunnels in `mole tunnel list --json`.
type tunnelRow struct {
	Name       string `json:"name"`
	Target     string `json:"target"`
	Mode       string `json:"mode"`
	DirectOnly bool   `json:"direct_only"`
	Protocol   string `json:"protocol"`
}

type tunnelList struct {
	// This machine's client, empty until its daemon has registered.
	ClientID string      `json:"client_id"`
	Tunnels  []tunnelRow `json:"tunnels"`
}

// served is the part of a `mole daemon --stats-json` line the menu shows.
type served struct {
	Relayed, Direct struct {
		Open int64 `json:"streams_open"`
	}
}

// parseStats reads one daemon line; its counters share the pipe with what it says.
func parseStats(line string) (served, bool) {
	var m struct {
		Stats *served `json:"stats"`
	}
	if !strings.HasPrefix(line, `{"stats":`) || json.Unmarshal([]byte(line), &m) != nil || m.Stats == nil {
		return served{}, false
	}
	return *m.Stats, true
}

// state is everything the menu is drawn from.
type state struct {
	who *identity
	// The tower did not answer: who stands, and nobody is signed out.
	unreachable bool
	tunnels     []tunnelRow
	serving     bool
	running     bool
	failed      string
	served      served
	problem     string
	// Why the CLI could not answer at the last poll; it clears itself, problem does not.
	broken string
}

// menu is what each line says; an empty line is hidden.
type menu struct {
	Status   string
	Inputs   string
	Daemon   string
	Problem  string
	Console  string
	Tunnels  []string
	SignedIn bool
}

func buildMenu(s state) menu {
	m := menu{Problem: cmpOr(s.problem, s.broken)}
	if s.who == nil {
		m.Status = "Not signed in"
		if s.unreachable {
			m.Status = "Tower unreachable"
		}
		return m
	}
	m.SignedIn = true
	host := s.who.Tower
	if u, err := url.Parse(s.who.Tower); err == nil && u.Host != "" {
		host = u.Host
	}
	m.Status = host
	// Never an id: it says nothing to a person.
	if person := cmpOr(s.who.Name, s.who.Username); person != "" {
		m.Status = person + " on " + host
	}
	if s.unreachable {
		m.Status += " (tower unreachable)"
	}
	names := make([]string, 0, len(s.who.Inputs))
	for name := range s.who.Inputs {
		names = append(names, name)
	}
	slices.Sort(names)
	for i, name := range names {
		names[i] = name + ": " + s.who.Inputs[name]
	}
	m.Inputs = strings.Join(names, " · ")
	m.Console = consoleURL(s.who.Console)
	for _, t := range s.tunnels {
		m.Tunnels = append(m.Tunnels, tunnelLine(t))
	}
	switch {
	case s.running:
		m.Daemon = fmt.Sprintf("Serving %d tunnels · %d streams open", len(s.tunnels), s.served.Relayed.Open+s.served.Direct.Open)
	case s.serving && s.failed != "":
		m.Daemon = "Stopped: " + s.failed
	default:
		m.Daemon = "Off"
	}
	return m
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func tunnelLine(t tunnelRow) string {
	mode := t.Mode
	if t.DirectOnly {
		mode += " only"
	}
	if t.Protocol != "" {
		mode = strings.ToUpper(t.Protocol) + " " + mode
	}
	return t.Name + " → " + cmpOr(t.Target, "?") + " · " + mode
}

// consoleURL is the tower's console when it is a web address: the tower chose the
// string, and it is handed to the system's URL opener.
func consoleURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return s
}

// towerDown tells a tower that did not answer from being signed out, by whoami's last
// line: a login that can no longer be refreshed is signed out. As the Mac app reads it.
func towerDown(said string) bool {
	return strings.HasPrefix(said, "error: query ") && !strings.Contains(said, "status 401") && !strings.Contains(said, "run `login` again")
}

// signedOut is whoami's last line when nobody is signed in, or the login has ended.
func signedOut(said string) bool {
	return strings.HasPrefix(said, "error: not signed in") || strings.Contains(said, "status 401") || strings.Contains(said, "run `login` again")
}

// findCLI is the mole next to this executable, else the one on PATH.
func findCLI(exe string) string {
	name := "mole"
	if runtime.GOOS == "windows" {
		name = "mole.exe"
	}
	beside := filepath.Join(filepath.Dir(exe), name)
	if info, err := os.Stat(beside); err == nil && !info.IsDir() {
		return beside
	}
	if found, err := exec.LookPath(name); err == nil {
		return found
	}
	return name
}

// lastLine is where the CLI says why it failed.
func lastLine(said string) string {
	lines := strings.Split(strings.TrimSpace(said), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// reason is the CLI's last line as a person reads it.
func reason(said string) string {
	return strings.TrimPrefix(lastLine(said), "error: ")
}
