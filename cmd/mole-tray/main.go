// fyne.io/systray needs cgo on macOS, and ./... must still build there without it.
//go:build !darwin || cgo

// mole-tray is a system-tray front for the mole CLI on Windows and Linux. It has no
// logic of its own: it runs the CLI and reads its --json output, as the Mac app does.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"time"

	"fyne.io/systray"
)

// shortcut: more tunnels than this are counted, not listed; a submenu when a machine serves that many.
const tunnelSlots = 12

type result struct {
	seq       int
	who       *identity
	down      bool
	tunnels   []tunnelRow
	tunnelsOK bool
	problem   string
	broken    string
}

type event struct {
	cmd    *exec.Cmd
	stats  *served
	exited bool
	last   string
}

type tray struct {
	cli string
	s   state
	// The tower of the last sign-in seen: the CLI forgets it at logout.
	tower string

	seq int
	// A poll is out: a tick must not supersede it, or a slow tower is never heard.
	pending bool
	results chan result
	events  chan event
	cmd     *exec.Cmd
	done    chan struct{}

	shown                                   *menu
	status, inputs, daemon, problem, more   *systray.MenuItem
	slots                                   []*systray.MenuItem
	signIn, console, signOut, serve, atBoot *systray.MenuItem
	quit                                    *systray.MenuItem
}

func main() {
	systray.Run(onReady, nil)
}

func onReady() {
	exe, _ := os.Executable()
	t := &tray{cli: findCLI(exe), results: make(chan result), events: make(chan event)}
	// shortcut: "Serve tunnels" is on at every start, the CLI has nowhere to keep it; a setting in the CLI when that matters.
	t.s.serving = true

	systray.SetIcon(icon)
	systray.SetTooltip("Mole")
	line := func() *systray.MenuItem {
		item := systray.AddMenuItem("", "")
		item.Disable()
		item.Hide()
		return item
	}
	t.status, t.inputs, t.daemon, t.problem = line(), line(), line(), line()
	systray.AddSeparator()
	for range tunnelSlots {
		t.slots = append(t.slots, line())
	}
	t.more = line()
	systray.AddSeparator()
	t.signIn = systray.AddMenuItem("Sign In…", "")
	t.console = systray.AddMenuItem("Open Dashboard", "")
	t.signOut = systray.AddMenuItem("Sign Out", "")
	t.serve = systray.AddMenuItemCheckbox("Serve tunnels", "", true)
	t.atBoot = systray.AddMenuItemCheckbox("Start at login", "", autostartSupported && autostartEnabled())
	if !autostartSupported {
		t.atBoot.Hide()
	}
	systray.AddSeparator()
	t.quit = systray.AddMenuItem("Quit", "")
	go t.loop()
}

func (t *tray) loop() {
	tick := time.NewTicker(10 * time.Second)
	t.refresh(nil)
	for {
		t.render()
		select {
		case <-tick.C:
			if !t.pending {
				t.refresh(nil)
			}
		case r := <-t.results:
			t.apply(r)
		case e := <-t.events:
			t.daemonSaid(e)
		case <-t.signIn.ClickedCh:
			// The poll notices the sign-in once the person has finished it there.
			t.s.problem = ""
			if err := signIn(t.cli, t.tower); err != nil {
				t.s.problem = "Sign-in could not start: " + err.Error()
			}
		case <-t.console.ClickedCh:
			t.s.problem = ""
			if u := buildMenu(t.s).Console; u != "" {
				if err := openURL(u); err != nil {
					t.s.problem = err.Error()
				}
			}
		case <-t.signOut.ClickedCh:
			t.s.problem = ""
			// The daemon goes first, so its session is not revoked under it.
			t.stopAndWait()
			t.s.who, t.s.unreachable, t.s.tunnels = nil, false, nil
			t.refresh([]string{"logout"})
		case <-t.serve.ClickedCh:
			t.s.problem = ""
			t.s.serving = !t.s.serving
			if t.s.serving {
				t.serve.Check()
			} else {
				t.serve.Uncheck()
			}
			t.reconcile()
		case <-t.atBoot.ClickedCh:
			t.s.problem = ""
			on := !t.atBoot.Checked()
			if err := setAutostart(on); err != nil {
				t.s.problem = err.Error()
			} else if on {
				t.atBoot.Check()
			} else {
				t.atBoot.Uncheck()
			}
		case <-t.quit.ClickedCh:
			t.stopAndWait()
			systray.Quit()
			return
		}
	}
}

// refresh asks the CLI who is signed in and what this machine serves, after running
// first when there is something to do. Only the newest answer is kept.
func (t *tray) refresh(first []string) {
	t.seq++
	t.pending = true
	seq, cli := t.seq, t.cli
	go func() {
		r := result{seq: seq}
		if first != nil {
			if _, said, err := run(cli, first...); err != nil {
				r.problem = reason(said)
			}
		}
		out, said, err := run(cli, "whoami", "--json")
		var who identity
		if err != nil || json.Unmarshal(out, &who) != nil {
			r.down = towerDown(said)
			// What is left is the CLI itself failing: missing, too old, a broken config.
			if !r.down && !signedOut(said) {
				r.broken = reason(said)
			}
			t.results <- r
			return
		}
		r.who = &who
		var list tunnelList
		if out, _, err := run(cli, "tunnel", "list", "--json"); err == nil && json.Unmarshal(out, &list) == nil {
			// Before this machine has registered the CLI lists every tunnel in reach, none of them its own.
			if list.ClientID == "" {
				list.Tunnels = nil
			}
			r.tunnels, r.tunnelsOK = list.Tunnels, true
		}
		t.results <- r
	}()
}

func (t *tray) apply(r result) {
	if r.seq != t.seq {
		return
	}
	t.pending, t.s.broken = false, r.broken
	if r.problem != "" {
		t.s.problem = r.problem
	}
	switch {
	case r.who != nil:
		t.s.who, t.s.unreachable, t.tower = r.who, false, r.who.Tower
		// A list that could not be read leaves the last one standing.
		if r.tunnelsOK {
			t.s.tunnels = r.tunnels
		}
	case r.down:
		t.s.unreachable = true
	default:
		t.s.who, t.s.unreachable, t.s.tunnels = nil, false, nil
	}
	t.reconcile()
}

// reconcile runs the daemon while it should run: signed in, or a tower that only did
// not answer. One that ended on its own is started again here, at the next poll.
func (t *tray) reconcile() {
	if !t.s.serving || (t.s.who == nil && !t.s.unreachable) {
		t.stop()
		return
	}
	if t.cmd != nil {
		return
	}
	cmd := exec.Command(t.cli, "daemon", "--stats-json")
	hideWindow(cmd)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		t.s.failed = err.Error()
		return
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		pw.Close()
	}()
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(nil, 1<<20)
		last := ""
		for sc.Scan() {
			if s, ok := parseStats(sc.Text()); ok {
				t.events <- event{cmd: cmd, stats: &s}
			} else if sc.Text() != "" {
				last = sc.Text()
			}
		}
		// A line too long to scan must not leave the daemon blocked on a full pipe.
		_, _ = io.Copy(io.Discard, pr)
		close(done)
		t.events <- event{cmd: cmd, exited: true, last: last}
	}()
	t.cmd, t.done = cmd, done
	t.s.running, t.s.failed, t.s.served = true, "", served{}
}

func (t *tray) daemonSaid(e event) {
	// One that was stopped is no longer the current one.
	if e.cmd != t.cmd {
		return
	}
	if e.stats != nil {
		t.s.served = *e.stats
		return
	}
	t.cmd, t.done, t.s.running = nil, nil, false
	t.s.failed = reason(e.last)
	if t.s.failed == "" {
		t.s.failed = fmt.Sprintf("mole daemon ended (%d)", e.cmd.ProcessState.ExitCode())
	}
}

func (t *tray) stop() {
	if t.cmd != nil {
		stopProcess(t.cmd.Process)
	}
	t.cmd, t.done, t.s.running, t.s.failed = nil, nil, false, ""
}

// stopAndWait gives the daemon the time to leave the tower before the tray goes on.
// shortcut: a tray that is killed leaves its daemon running; a job object on Windows when that matters.
func (t *tray) stopAndWait() {
	cmd, done := t.cmd, t.done
	t.stop()
	if cmd == nil {
		return
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-done:
			return
		case <-t.events:
		case <-timeout:
			_ = cmd.Process.Kill()
			return
		}
	}
}

func (t *tray) render() {
	m := buildMenu(t.s)
	if t.shown != nil && reflect.DeepEqual(*t.shown, m) {
		return
	}
	t.shown = &m
	show := func(item *systray.MenuItem, title string) {
		if title == "" {
			item.Hide()
			return
		}
		item.SetTitle(title)
		item.Show()
	}
	show(t.status, m.Status)
	show(t.inputs, m.Inputs)
	show(t.daemon, m.Daemon)
	show(t.problem, m.Problem)
	for i, slot := range t.slots {
		title := ""
		if i < len(m.Tunnels) {
			title = m.Tunnels[i]
		}
		show(slot, title)
	}
	title := ""
	if extra := len(m.Tunnels) - tunnelSlots; extra > 0 {
		title = fmt.Sprintf("and %d more", extra)
	}
	show(t.more, title)
	visible := func(item *systray.MenuItem, on bool) {
		if on {
			item.Show()
		} else {
			item.Hide()
		}
	}
	visible(t.signIn, !m.SignedIn)
	visible(t.signOut, m.SignedIn)
	visible(t.console, m.Console != "")
}

// run runs the CLI once: what it printed, and what it said on stderr.
func run(cli string, args ...string) ([]byte, string, error) {
	// The CLI waits on a silent tower for as long as the connection hangs.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, args...)
	hideWindow(cmd)
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, "error: query the tower: no answer in 20 seconds", ctx.Err()
	}
	if err != nil && said.Len() == 0 {
		return nil, err.Error(), err
	}
	return out, lastLine(said.String()), err
}
