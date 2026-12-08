package transport

import (
	"context"
	"net"
)

func init() { Register(&tcpTransport{}) }

// tcpTransport carries the yamux session directly over TCP. The advertised
// Address is "host:port".
type tcpTransport struct{}

func (t *tcpTransport) Name() string { return NameTCP }

func (t *tcpTransport) Listen(cfg ListenConfig) (Listener, error) {
	bind := cfg.Bind
	if bind == "" {
		bind = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return nil, err
	}
	hostPort, err := advertisedHostPort(ln.Addr(), cfg)
	if err != nil {
		ln.Close()
		return nil, err
	}
	if cfg.ProxyProtocol {
		ln = RequireProxyHeaders(ln)
	}
	return &tcpListener{
		tcp:      ln,
		endpoint: Endpoint{Transport: NameTCP, Address: hostPort},
	}, nil
}

func (t *tcpTransport) Dial(ctx context.Context, cfg DialConfig) (Session, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", cfg.Address)
	if err != nil {
		return nil, err
	}
	return ClientSession(conn)
}

type tcpListener struct {
	tcp      net.Listener
	endpoint Endpoint
}

func (l *tcpListener) Accept() (Session, error) {
	conn, err := l.tcp.Accept()
	if err != nil {
		return nil, err
	}
	sess, err := ServerSession(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return sess, nil
}

func (l *tcpListener) Endpoint() Endpoint { return l.endpoint }

func (l *tcpListener) Close() error { return l.tcp.Close() }

var (
	_ Transport = (*tcpTransport)(nil)
	_ Listener  = (*tcpListener)(nil)
)
