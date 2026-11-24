package server

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"

	"github.com/PacketStream-LLC/mole/internal/protocol"
)

func sumRecords(records []protocol.TrafficRecord) (up, down uint64) {
	for _, r := range records {
		up += r.BytesUp
		down += r.BytesDown
	}
	return up, down
}

// Collecting while the copy loops are still writing must neither lose nor double count
// a byte: the deltas of every collection add up to exactly what was written.
func TestTrafficMeterDeltasAddUpUnderConcurrentWrites(t *testing.T) {
	meter := newTrafficMeter()
	m := meter.open(protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}, protocol.TrafficLegBoth, streamOrigin{})

	const writers, writes, chunk = 4, 5000, 7
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range writes {
				m.up.Add(chunk)
				m.down.Add(1)
			}
		}()
	}

	var up, down uint64
	stop := make(chan struct{})
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		for {
			select {
			case <-stop:
				return
			default:
				u, d := sumRecords(meter.collect())
				up, down = up+u, down+d
			}
		}
	}()
	wg.Wait()
	close(stop)
	<-collected
	m.close()
	u, d := sumRecords(meter.collect())
	up, down = up+u, down+d

	if want := uint64(writers * writes * chunk); up != want {
		t.Fatalf("up = %d, want %d", up, want)
	}
	if want := uint64(writers * writes); down != want {
		t.Fatalf("down = %d, want %d", down, want)
	}
}

// A stream that opens and ends between two collections is still reported, once, with
// its final bytes, and then forgotten.
func TestTrafficMeterReportsShortStreamOnceAndForgetsIt(t *testing.T) {
	meter := newTrafficMeter()
	m := meter.open(protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}, protocol.TrafficLegConsumer, streamOrigin{})
	m.up.Add(100)
	m.down.Add(40)
	m.close()

	records := meter.collect()
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	r := records[0]
	if r.BytesUp != 100 || r.BytesDown != 40 || r.StreamsOpened != 1 || r.StreamsClosed != 1 {
		t.Fatalf("unexpected record %+v", r)
	}
	if r.Leg != protocol.TrafficLegConsumer || r.SessionID != "s1" || r.TunnelID != "t1" {
		t.Fatalf("record lost its keys: %+v", r)
	}
	if again := meter.collect(); len(again) != 0 {
		t.Fatalf("a finished stream was reported again: %+v", again)
	}
	if len(meter.streams) != 0 {
		t.Fatalf("a finished stream was kept after its last report")
	}
}

// Streams of one session on one segment merge into one record; an idle stream says
// nothing once its opening has been reported.
func TestTrafficMeterMergesStreamsAndSkipsIdle(t *testing.T) {
	meter := newTrafficMeter()
	hello := protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}
	a := meter.open(hello, protocol.TrafficLegBoth, streamOrigin{})
	b := meter.open(hello, protocol.TrafficLegBoth, streamOrigin{})
	a.up.Add(10)
	b.up.Add(5)

	records := meter.collect()
	if len(records) != 1 || records[0].BytesUp != 15 || records[0].StreamsOpened != 2 {
		t.Fatalf("streams were not merged: %+v", records)
	}
	if idle := meter.collect(); len(idle) != 0 {
		t.Fatalf("idle streams were reported: %+v", idle)
	}
}

// A report the tower did not acknowledge is resent, under the same sequence number,
// before anything newer, and nothing is lost meanwhile.
func TestTrafficReporterResendsUnacknowledgedInOrder(t *testing.T) {
	meter := newTrafficMeter()
	var (
		fail bool
		sent []protocol.TrafficReportPayload
	)
	rep := newTrafficReporter(meter, func(_ context.Context, p protocol.TrafficReportPayload) error {
		if fail {
			return errors.New("tower unreachable")
		}
		sent = append(sent, p)
		return nil
	})
	m := meter.open(protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}, protocol.TrafficLegBoth, streamOrigin{})

	fail = true
	m.up.Add(1)
	rep.flush(context.Background())
	m.up.Add(2)
	rep.flush(context.Background())
	if len(rep.pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(rep.pending))
	}

	fail = false
	m.up.Add(4)
	rep.flush(context.Background())
	if len(sent) != 3 || len(rep.pending) != 0 {
		t.Fatalf("sent %d reports, %d pending; want 3 and 0", len(sent), len(rep.pending))
	}
	var total uint64
	for i, p := range sent {
		if i > 0 && p.Seq != sent[i-1].Seq+1 {
			t.Fatalf("sequence went %d -> %d", sent[i-1].Seq, p.Seq)
		}
		u, _ := sumRecords(p.Records)
		total += u
	}
	if total != 7 {
		t.Fatalf("delivered %d bytes, want 7", total)
	}
}

// An empty window sends nothing, so a quiet server does not spend sequence numbers.
func TestTrafficReporterSkipsEmptyWindows(t *testing.T) {
	calls := 0
	rep := newTrafficReporter(newTrafficMeter(), func(context.Context, protocol.TrafficReportPayload) error {
		calls++
		return nil
	})
	seq := rep.seq
	rep.flush(context.Background())
	if calls != 0 || rep.seq != seq {
		t.Fatalf("an empty window was reported")
	}
}

// A consumer stream's record carries where the consumer came from and the server
// address it reached; a refused one is counted as a denial with its reason.
func TestMeterRecordsOriginAndDenials(t *testing.T) {
	meter := newTrafficMeter()
	origin := streamOrigin{
		src:      netip.MustParseAddrPort("203.0.113.7:51234"),
		dst:      netip.MustParseAddrPort("[::ffff:198.51.100.1]:7100"),
		protocol: "tcp",
	}
	m := meter.open(protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}, protocol.TrafficLegBoth, origin)
	m.up.Add(10)
	m.close()
	meter.deny(protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}, origin, "invalid ticket")
	meter.deny(protocol.StreamHello{SessionID: "s1", TunnelID: "t1"}, origin, "invalid ticket")

	recs := meter.collect()
	if len(recs) != 2 {
		t.Fatalf("got %d records, want the bridged stream and the denials apart: %+v", len(recs), recs)
	}
	for _, r := range recs {
		if r.SrcIP != "203.0.113.7" || r.SrcPort != 51234 || r.DstIP != "198.51.100.1" || r.DstPort != 7100 || r.Protocol != "tcp" {
			t.Fatalf("origin not carried, or not unmapped: %+v", r)
		}
		switch {
		case r.DenyReason == "invalid ticket":
			if r.StreamsDenied != 2 || r.BytesUp != 0 || r.StreamsOpened != 0 {
				t.Fatalf("denials miscounted: %+v", r)
			}
		case r.BytesUp != 10 || r.StreamsDenied != 0:
			t.Fatalf("bridged stream miscounted: %+v", r)
		}
	}
	if recs := meter.collect(); len(recs) != 0 {
		t.Fatalf("denials reported twice: %+v", recs)
	}
}
