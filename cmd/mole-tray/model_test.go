//go:build !darwin || cgo

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestBuildMenu(t *testing.T) {
	if got := buildMenu(state{}); got.Status != "Not signed in" || got.SignedIn || got.Daemon != "" {
		t.Fatalf("signed out: %+v", got)
	}
	if got := buildMenu(state{broken: "old", problem: "new"}); got.Problem != "new" {
		t.Fatalf("problem: %+v", got)
	}
	if got := buildMenu(state{broken: "no mole"}); got.Problem != "no mole" {
		t.Fatalf("broken: %+v", got)
	}
	if got := buildMenu(state{unreachable: true}); got.Status != "Tower unreachable" {
		t.Fatalf("unreachable: %+v", got)
	}

	// What the CLI prints, so the field names are the CLI's.
	var who identity
	var list tunnelList
	if err := json.Unmarshal([]byte(`{"tower":"https://tower.example.com","user":"6f1c","username":"alice","inputs":{"project":"Blue"},"console":"https://console.example.com/x","admin":false}`), &who); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"client_id":"c1","tunnels":[{"id":"9a0e","name":"db","client_id":"c1","target":"127.0.0.1:5432","mode":"direct","direct_only":true},{"id":"9a0f","name":"web","client_id":"c1","mode":"relay"}]}`), &list); err != nil {
		t.Fatal(err)
	}
	stats, ok := parseStats(`{"stats":{"relayed":{"bytes_up":1,"bytes_down":2,"streams_opened":3,"streams_open":2},"direct":{"streams_open":1}}}`)
	if !ok {
		t.Fatal("stats line not read")
	}
	if _, ok := parseStats("connected to tower"); ok {
		t.Fatal("a log line read as stats")
	}

	got := buildMenu(state{who: &who, tunnels: list.Tunnels, serving: true, running: true, served: stats})
	want := menu{
		Status:   "alice on tower.example.com",
		Inputs:   "project: Blue",
		Daemon:   "Serving 2 tunnels · 3 streams open",
		Console:  "https://console.example.com/x",
		Tunnels:  []string{"db → 127.0.0.1:5432 · direct only", "web → ? · relay"},
		SignedIn: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("signed in:\n got %+v\nwant %+v", got, want)
	}

	if got := buildMenu(state{who: &who, serving: true, failed: "no route"}); got.Daemon != "Stopped: no route" {
		t.Fatalf("failed: %q", got.Daemon)
	}
	if got := buildMenu(state{who: &who, failed: "old"}); got.Daemon != "Off" {
		t.Fatalf("off: %q", got.Daemon)
	}
}

func TestConsoleURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"https://c.example.com/": "https://c.example.com/",
		"http://127.0.0.1:8080":  "http://127.0.0.1:8080",
		"file:///etc/passwd":     "",
		"calc.exe":               "",
		"javascript:alert(1)":    "",
	} {
		if got := consoleURL(in); got != want {
			t.Errorf("consoleURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTowerDown(t *testing.T) {
	for said, want := range map[string]bool{
		"error: not signed in; run `login` first":                  false,
		"error: query https://t: dial tcp: connection refused":     true,
		"error: query https://t: status 401":                       false,
		"error: query https://t: token expired; run `login` again": false,
		"": false,
	} {
		if got := towerDown(said); got != want {
			t.Errorf("towerDown(%q) = %v", said, got)
		}
	}
}

func TestSignedOut(t *testing.T) {
	for said, want := range map[string]bool{
		"error: not signed in; run `login` first":                  true,
		"error: not signed in to https://a; the stored login is…":  true,
		"error: query https://t: status 401":                       true,
		"error: query https://t: token expired; run `login` again": true,
		"unknown flag: --json":                                     false,
		`exec: "mole.exe": executable file not found in %PATH%`:    false,
	} {
		if got := signedOut(said); got != want {
			t.Errorf("signedOut(%q) = %v", said, got)
		}
	}
}

func TestFindCLI(t *testing.T) {
	name := "mole"
	if runtime.GOOS == "windows" {
		name = "mole.exe"
	}
	dir := t.TempDir()
	t.Setenv("PATH", "")
	if got := findCLI(filepath.Join(dir, "mole-tray")); got != name {
		t.Fatalf("nothing found: %q", got)
	}
	beside := filepath.Join(dir, name)
	if err := os.WriteFile(beside, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findCLI(filepath.Join(dir, "mole-tray")); got != beside {
		t.Fatalf("beside: %q", got)
	}
	// PATH is the fallback when nothing is beside the tray.
	t.Setenv("PATH", dir)
	if got := findCLI(filepath.Join(t.TempDir(), "mole-tray")); got != beside {
		t.Fatalf("PATH: %q", got)
	}
}

func TestReason(t *testing.T) {
	if got := reason("warming up\nerror: no tower\n"); got != "no tower" {
		t.Fatalf("%q", got)
	}
}
