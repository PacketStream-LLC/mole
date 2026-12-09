package client

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/PacketStream-LLC/mole/internal/agent"
	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/internal/towerclient"
)

// Peer-to-peer traffic accounting. A peer-to-peer stream is seen by nobody but its two
// ends, so the exporting end counts it per session and reports the deltas to the tower
// the way a server reports what it relayed (see internal/server/traffic.go). The tower
// keeps them apart from relayed traffic: they are this client's word, and never billed.

// p2pSession counts one peer-to-peer session's streams.
type p2pSession struct {
	tunnelID string
	// up counts consumer -> target bytes and down the reverse.
	up, down atomic.Uint64

	// The rest is guarded by p2pMeter.mu. open is the streams still flowing.
	open                     int
	opened, closed           uint32
	reportedUp, reportedDown uint64
}

// p2pMeter holds the sessions with something left to report. A nil meter counts
// nothing, which is how reporting is turned off.
type p2pMeter struct {
	mu       sync.Mutex
	sessions map[string]*p2pSession
}

func newP2PMeter() *p2pMeter { return &p2pMeter{sessions: make(map[string]*p2pSession)} }

// begin counts a stream opening on a session and returns the session to add bytes to.
func (m *p2pMeter) begin(sessionID, tunnelID string) *p2pSession {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok {
		s = &p2pSession{tunnelID: tunnelID}
		m.sessions[sessionID] = s
	}
	s.open++
	s.opened++
	return s
}

// end counts a stream closing. Every byte of it was added before this.
func (m *p2pMeter) end(s *p2pSession) {
	if m == nil {
		return
	}
	m.mu.Lock()
	s.open--
	s.closed++
	m.mu.Unlock()
}

// collect takes every session's delta since the previous collection and forgets the
// sessions with no stream left, whose counters are final because end holds the lock.
func (m *p2pMeter) collect() []protocol.TrafficRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var records []protocol.TrafficRecord
	for id, s := range m.sessions {
		up, down := s.up.Load(), s.down.Load()
		rec := protocol.TrafficRecord{
			SessionID: id, TunnelID: s.tunnelID,
			BytesUp: up - s.reportedUp, BytesDown: down - s.reportedDown,
			StreamsOpened: s.opened, StreamsClosed: s.closed,
		}
		s.reportedUp, s.reportedDown, s.opened, s.closed = up, down, 0, 0
		if s.open == 0 {
			delete(m.sessions, id)
		}
		// An idle session has nothing to report.
		if rec.BytesUp == 0 && rec.BytesDown == 0 && rec.StreamsOpened == 0 && rec.StreamsClosed == 0 {
			continue
		}
		records = append(records, rec)
	}
	return records
}

// sendTrafficReport delivers one report. A tower from before clients reported traffic
// refuses it for good, so the report is dropped and no other is sent until the tower is
// reconnected to, which is when it may have been upgraded.
func (c *Client) sendTrafficReport(ctx context.Context, report protocol.TrafficReportPayload) error {
	if c.trafficRefused.Load() {
		return nil
	}
	_, err := agent.Request[protocol.TrafficReportAckPayload](ctx, c.agent, protocol.MsgTrafficReport, report)
	var rejected *towerclient.RejectedError
	if errors.As(err, &rejected) && rejected.Message == protocol.TrafficReportServerOnly {
		c.trafficRefused.Store(true)
		logs.Debugf("this tower does not take peer-to-peer traffic reports; not sending them")
		return nil
	}
	return err
}
