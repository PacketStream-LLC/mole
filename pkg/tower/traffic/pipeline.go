package traffic

import (
	"context"
	"sync"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
)

const (
	// defaultMaxBuffered bounds the events held between a report arriving and the sink
	// taking them. When it is full the tower refuses reports, and servers keep them
	// until it has room, so a slow sink pushes back instead of growing the tower.
	defaultMaxBuffered = 200_000
	// defaultBatchSize is how many events trigger a write before the timer does.
	defaultBatchSize = 1000
	// defaultFlushInterval is the longest an event waits to be written.
	defaultFlushInterval = time.Second
	// closeTimeout bounds the last write at shutdown.
	closeTimeout = 10 * time.Second
)

// Pipeline buffers attributed events and writes them to a Sink in batches, off the
// RPC path. A report is acknowledged once its events are buffered here.
type Pipeline struct {
	sink          Sink
	maxBuffered   int
	batchSize     int
	flushInterval time.Duration

	mu sync.Mutex
	// failed is a batch the sink refused, retried before anything newer so the sink
	// sees events in order.
	failed []Event
	buf    []Event
	kick   chan struct{}

	cancel context.CancelFunc
	done   chan struct{}
}

// NewPipeline starts a pipeline writing to sink. Close stops it.
func NewPipeline(sink Sink) *Pipeline {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Pipeline{
		sink:          sink,
		maxBuffered:   defaultMaxBuffered,
		batchSize:     defaultBatchSize,
		flushInterval: defaultFlushInterval,
		kick:          make(chan struct{}, 1),
		cancel:        cancel,
		done:          make(chan struct{}),
	}
	go p.run(ctx)
	return p
}

// Offer buffers events for writing. It takes all of them or none, reporting false when
// there is no room, so a report is never half-accepted.
func (p *Pipeline) Offer(events []Event) bool {
	if len(events) == 0 {
		return true
	}
	p.mu.Lock()
	if len(p.buf)+len(p.failed)+len(events) > p.maxBuffered {
		p.mu.Unlock()
		return false
	}
	p.buf = append(p.buf, events...)
	full := len(p.buf) >= p.batchSize
	p.mu.Unlock()
	if full {
		select {
		case p.kick <- struct{}{}:
		default:
		}
	}
	return true
}

func (p *Pipeline) run(ctx context.Context) {
	defer close(p.done)
	ticker := time.NewTicker(p.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-p.kick:
		}
		p.flush(ctx)
	}
}

// flush writes the retried batch, if any, then everything buffered, stopping at the
// first failure.
func (p *Pipeline) flush(ctx context.Context) {
	for {
		p.mu.Lock()
		batch := p.failed
		p.failed = nil
		if batch == nil {
			n := min(len(p.buf), p.batchSize)
			if n == 0 {
				p.mu.Unlock()
				return
			}
			batch = append([]Event(nil), p.buf[:n]...)
			p.buf = append(p.buf[:0], p.buf[n:]...)
		}
		p.mu.Unlock()

		if err := p.sink.Write(ctx, batch); err != nil {
			logs.Warnf("traffic: writing %d events failed, retrying: %v", len(batch), err)
			p.mu.Lock()
			p.failed = batch
			p.mu.Unlock()
			return
		}
	}
}

// Close stops the pipeline after one last attempt to write what it holds, then closes
// the sink.
func (p *Pipeline) Close() error {
	p.cancel()
	<-p.done
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	p.flush(ctx)
	p.mu.Lock()
	lost := len(p.buf) + len(p.failed)
	p.mu.Unlock()
	if lost > 0 {
		logs.Warnf("traffic: %d events were not written before shutdown", lost)
	}
	return p.sink.Close()
}
