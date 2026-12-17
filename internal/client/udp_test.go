package client

import (
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

// An older tower of the same deployment pushes assignments without the protocol.
func TestUDPTunnelStaysUDPWhenAPushOmitsIt(t *testing.T) {
	c := &Client{}
	c.replaceTargets([]protocol.TunnelAssignment{{ID: "dns", Protocol: protocol.ProtocolUDP}, {ID: "web"}})
	c.replaceTargets([]protocol.TunnelAssignment{{ID: "dns"}, {ID: "web"}})
	if !c.isUDP("dns") || c.isUDP("web") {
		t.Fatalf("dns udp=%v, web udp=%v", c.isUDP("dns"), c.isUDP("web"))
	}
}
