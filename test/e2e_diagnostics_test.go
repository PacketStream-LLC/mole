package e2e

// Reporting a failure that used to be silent.
//
// An export socket accepts a connection, brokering the session fails, and the connection
// is closed. To whoever is on the far end -- socat, nginx, psql -- that is a bare "broken
// pipe" with no indication of which hop failed or why, while the reason was known at the
// moment it happened and thrown away.

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/config"
	"github.com/PacketStream-LLC/mole/pkg/molesdk"
)

// A tunnel that cannot be reached reports WHY, rather than closing the connection
// silently.
//
// The setup is the real one: a tunnel exists, so a socket is bound for it, but no server
// is running to carry a relayed session. Connecting to the socket therefore fails at the
// broker, which is precisely the case that produced an unexplained broken pipe.
func TestUnreachableTunnelReportsWhy(t *testing.T) {
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Deliberately NO server agent: a relayed tunnel has nothing to carry it.
	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL: towerURL, Token: token, Name: "exporter", StateFile: stateFile,
	})
	clientID := clientIDFromState(t, stateFile)

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))
	tun, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientID, Name: "echo", Target: echoAddr,
	})
	if err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	// Capture what the export path reports. Not parallel: the log destination is
	// process-wide.
	var out lockedBuffer
	restore := logs.SetOutput(&out)
	defer restore()

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	dir := filepath.Join(socketDir(t), "export")
	sockPath := filepath.Join(dir, tun.ID+".sock")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create export dir: %v", err)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("bind %s: %v", sockPath, err)
	}
	exp := consumer.Export(ctx, tun.ID, ln)
	defer exp.Close()

	// Connect and write, the way socat does. The write may succeed into the socket
	// buffer; what matters is that the daemon said why it could not carry it.
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial %s: %v", sockPath, err)
	}
	_, _ = conn.Write([]byte("hello\n"))
	buf := make([]byte, 64)
	_, _ = conn.Read(buf) // expected to fail: the far side closes
	_ = conn.Close()

	waitFor(t, func() bool { return out.Len() > 0 }, "the failure to be reported")

	got := out.String()
	if !strings.Contains(got, tun.ID) {
		t.Errorf("the report does not name the tunnel, so an operator cannot tell which "+
			"one failed: %q", got)
	}
	// The cause has to travel too. "could not reach it" alone is the same dead end as a
	// broken pipe; "no server available" is the sentence that says what to fix.
	if !strings.Contains(got, "server") {
		t.Errorf("the report does not carry the reason the broker gave: %q", got)
	}
	// And it must say WHICH cause it was. This setup registers the exporting client and
	// stops it, so the tunnel exists while nothing is serving it.
	if !strings.Contains(got, "not connected") {
		t.Errorf("the report does not distinguish this cause from the others, so an "+
			"operator still has to check each one: %q", got)
	}
}

// Each way a session can fail to be brokered says which one it was.
//
// "no server available" covers four different problems with four different fixes: the
// exporting client is offline, it is online but attached to nothing, the server it
// attached to went away, or no transport is shared between the consumer and that server.
// An operator told only the first half has to check all four.
func TestBrokerDenialNamesTheCause(t *testing.T) {
	t.Parallel()
	const token = "test-token"
	echoAddr := startEchoServer(t)
	towerURL := startTower(t, config.TowerConfig{BootstrapToken: token})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	consumer := connectSDK(t, ctx, molesdk.Options{
		TowerURL:  towerURL,
		Token:     token,
		StateFile: filepath.Join(t.TempDir(), "consumer.state.json"),
	})
	defer consumer.Close()

	rest := towerclient.NewREST(towerURL, auth.BearerAuthorizer(token))

	// 1. The exporting client has never connected: registered, then gone.
	stateFile := filepath.Join(t.TempDir(), "exporter.state.json")
	runClientOnce(t, ctx, config.ClientConfig{
		TowerURL: towerURL, Token: token, Name: "exporter", StateFile: stateFile,
	})
	offlineTunnel, err := rest.CreateTunnel(ctx, protocol.CreateTunnelRequest{
		ClientID: clientIDFromState(t, stateFile), Name: "offline", Target: echoAddr,
	})
	if err != nil {
		t.Fatalf("create tunnel: %v", err)
	}

	_, err = consumer.Dial(ctx, offlineTunnel.ID)
	if err == nil {
		t.Fatal("dialing a tunnel whose client is offline succeeded")
	}
	if !strings.Contains(err.Error(), "not connected") {
		t.Errorf("an offline exporting client should be reported as such, got: %v", err)
	}

	// 2. The exporting client IS connected, but no server exists for it to attach to.
	// A different cause, and it must read differently.
	startClientCfg(t, ctx, config.ClientConfig{
		TowerURL: towerURL, Token: token, Name: "exporter", StateFile: stateFile,
	})
	waitFor(t, func() bool {
		list, _ := apiGet[protocol.ListClientsResponse](t, ctx, towerURL, token, "/v1/clients")
		for _, c := range list.Clients {
			if c.ID == offlineTunnel.ClientID && c.Connected {
				return true
			}
		}
		return false
	}, "the exporting client to connect")

	_, err = consumer.Dial(ctx, offlineTunnel.ID)
	if err == nil {
		t.Fatal("dialing succeeded with no server running")
	}
	if !strings.Contains(err.Error(), "has not attached") {
		t.Errorf("a connected client with no server should be reported as unattached, got: %v", err)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
