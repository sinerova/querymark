package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/dnswire"
)

// udpTransport sends plain DNS over one connected UDP socket, matching
// responses to queries by ID and question. Truncated responses are retried
// over TCP.
type udpTransport struct {
	addr netip.AddrPort

	mu      sync.Mutex
	conn    *net.UDPConn
	closed  bool
	pending pendingSet
}

func newUDP(addr netip.AddrPort) *udpTransport { return &udpTransport{addr: addr} }

func (t *udpTransport) Connect(context.Context) (ConnInfo, error) {
	_, err := t.socket()
	return ConnInfo{}, err
}

func (t *udpTransport) socket() (*net.UDPConn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	if t.conn != nil {
		return t.conn, nil
	}
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(t.addr))
	if err != nil {
		return nil, err
	}
	t.conn = conn
	go t.readLoop(conn)
	return conn, nil
}

func (t *udpTransport) readLoop(conn *net.UDPConn) {
	buf := make([]byte, maxMessage)
	failures := 0
	for {
		n, err := conn.Read(buf)
		at := time.Now()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// ICMP errors (port unreachable and the like) surface as read
			// errors on a connected socket. They affect one packet, not
			// the socket, so keep reading unless they never stop.
			if failures++; failures > 1000 {
				_ = t.Close()
				return
			}
			continue
		}
		failures = 0
		if n >= 12 {
			t.pending.deliver(buf[:n], at)
		}
	}
}

func (t *udpTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	conn, err := t.socket()
	if err != nil {
		return nil, 0, err
	}
	id, p := t.pending.add(query)
	defer t.pending.remove(id)
	start := time.Now()
	if _, err := conn.Write(p.query); err != nil {
		return nil, 0, err
	}
	select {
	case r := <-p.ch:
		rtt := r.at.Sub(start)
		if !truncated(r.msg) {
			return r.msg, rtt, nil
		}
		// The answer does not fit in UDP: ask again over TCP, as a stub
		// resolver would, and count the whole cost.
		resp, tcpRTT, err := exchangeTCP(ctx, t.addr, query)
		return resp, rtt + tcpRTT, err
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}

func (t *udpTransport) Stats() ConnStats { return ConnStats{} }

func (t *udpTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.conn == nil {
		return nil
	}
	return t.conn.Close()
}

// exchangeTCP sends one query over a fresh TCP connection. Its round-trip
// time includes the TCP handshake, since that is the real cost of a
// truncation fallback.
func exchangeTCP(ctx context.Context, addr netip.AddrPort, query []byte) ([]byte, time.Duration, error) {
	start := time.Now()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addrString(addr))
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if err := writeFramed(conn, query); err != nil {
		return nil, 0, err
	}
	wantID := dnswire.ID(query)
	for {
		msg, err := readFramed(conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			return nil, 0, err
		}
		if len(msg) >= dnswire.HeaderLen && dnswire.ID(msg) == wantID && dnswire.SameQuestion(query, msg) {
			return msg, time.Since(start), nil
		}
	}
}
