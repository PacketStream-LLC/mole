package transport

import (
	"context"
	"net"
	"time"

	"github.com/hashicorp/yamux"
)

type yamuxSession struct {
	sess *yamux.Session
}

func (s *yamuxSession) Open(ctx context.Context) (net.Conn, error) {
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := s.sess.OpenStream()
		ch <- res{c, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return r.c, nil
	}
}

func (s *yamuxSession) Accept() (net.Conn, error) { return s.sess.Accept() }
func (s *yamuxSession) Close() error              { return s.sess.Close() }

// yamuxConfig enables keepalive, which holds NAT mappings and idle tunnel
// connections open.
func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 30 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
	return cfg
}

// ClientSession wraps a net.Conn as the client end of a yamux session.
func ClientSession(conn net.Conn) (Session, error) {
	cfg := yamuxConfig()
	s, err := yamux.Client(conn, cfg)
	if err != nil {
		return nil, err
	}
	return &yamuxSession{sess: s}, nil
}

// ServerSession wraps a net.Conn as the server end of a yamux session.
func ServerSession(conn net.Conn) (Session, error) {
	cfg := yamuxConfig()
	s, err := yamux.Server(conn, cfg)
	if err != nil {
		return nil, err
	}
	return &yamuxSession{sess: s}, nil
}
