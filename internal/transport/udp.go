package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sinerova/querymark/internal/clock"
	"github.com/sinerova/querymark/internal/dnswire"
)

// udpTransport sends plain DNS over one connected UDP socket, matching
// responses to queries by ID and question. Truncated responses are retried
// over TCP.
type udpTransport struct {
	addr    netip.AddrPort
	conn    atomic.Pointer[net.UDPConn] // the socket once dialed, until closed
	pending pendingSet

	mu     sync.Mutex // serializes dialing and closing
	closed bool
}

func newUDP(addr netip.AddrPort) *udpTransport { return &udpTransport{addr: addr} }

func (t *udpTransport) Connect(context.Context) (ConnInfo, error) {
	_, err := t.socket()
	return ConnInfo{}, err
}

// socket returns the socket, dialing it on first use. Queries find it
// without taking the lock.
func (t *udpTransport) socket() (*net.UDPConn, error) {
	if conn := t.conn.Load(); conn != nil {
		return conn, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	if conn := t.conn.Load(); conn != nil {
		return conn, nil
	}
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(t.addr))
	if err != nil {
		return nil, err
	}
	t.conn.Store(conn)
	go t.readLoop(conn)
	return conn, nil
}

func (t *udpTransport) readLoop(conn *net.UDPConn) {
	// Replies fit in 4 KiB: Querymark's queries advertise an EDNS(0)
	// payload size of 1232 bytes, and a larger answer comes back truncated
	// and is retried over TCP. Only a server that ignores the advertised
	// size can send more. Linux and macOS then cut the datagram short,
	// which makes the reply invalid; Windows reports an error instead, so
	// the query times out.
	buf := make([]byte, 4096)
	failures := 0
	for {
		n, err := conn.Read(buf)
		at := clock.Now()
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
		if n >= dnswire.HeaderLen {
			// buf is reused for the next read: deliver a copy.
			t.pending.deliver(buf[:n], at, true)
		}
	}
}

var _ TimeoutExchanger = (*udpTransport)(nil)

func (t *udpTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	return t.exchange(ctx, query, nil, time.Time{})
}

// ExchangeTimeout waits on a pooled timer rather than a context deadline,
// which would cost several allocations per query. Sending a datagram never
// blocks on ctx, so only the wait for the reply needs the timer.
func (t *udpTransport) ExchangeTimeout(ctx context.Context, query []byte, timeout time.Duration) ([]byte, time.Duration, error) {
	deadline := time.Now().Add(timeout)
	timer := getTimer(timeout)
	defer putTimer(timer)
	return t.exchange(ctx, query, timer.C, deadline)
}

// exchange sends query and waits for the reply until ctx ends or, if
// expired is not nil, until it fires, which means deadline has passed.
func (t *udpTransport) exchange(ctx context.Context, query []byte, expired <-chan time.Time, deadline time.Time) ([]byte, time.Duration, error) {
	conn, err := t.socket()
	if err != nil {
		return nil, 0, err
	}
	id, p := t.pending.add(query)
	start := clock.Now()
	if _, err := conn.Write(p.query); err != nil {
		t.pending.remove(id, p)
		return nil, 0, err
	}
	select {
	case <-p.done:
		msg, at := p.reply()
		rtt := at.Sub(start)
		if !truncated(msg) {
			return msg, rtt, nil
		}
		// The answer does not fit in UDP: ask again over TCP, as a stub
		// resolver would, and count the whole cost.
		if !deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		resp, tcpRTT, err := exchangeTCP(ctx, t.addr, query)
		return resp, rtt + tcpRTT, err
	case <-expired:
		t.pending.remove(id, p)
		return nil, 0, context.DeadlineExceeded
	case <-ctx.Done():
		t.pending.remove(id, p)
		return nil, 0, ctx.Err()
	}
}

// timers holds stopped timers for reuse. Since Go 1.23, a timer that has
// been stopped or reset never delivers a stale expiry, so a reused timer
// fires only for its new duration.
var timers sync.Pool

func getTimer(d time.Duration) *time.Timer {
	if t, ok := timers.Get().(*time.Timer); ok {
		t.Reset(d)
		return t
	}
	return time.NewTimer(d)
}

func putTimer(t *time.Timer) {
	t.Stop()
	timers.Put(t)
}

func (t *udpTransport) Stats() ConnStats { return ConnStats{} }

func (t *udpTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if conn := t.conn.Swap(nil); conn != nil {
		return conn.Close()
	}
	return nil
}

// exchangeTCP sends one query over a fresh TCP connection. Its round-trip
// time includes the TCP handshake, since that is the real cost of a
// truncation fallback.
func exchangeTCP(ctx context.Context, addr netip.AddrPort, query []byte) ([]byte, time.Duration, error) {
	start := clock.Now()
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
			// The connection's deadline is ctx's, which can pass a
			// moment before ctx reports it.
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return nil, 0, context.DeadlineExceeded
			}
			return nil, 0, err
		}
		if len(msg) >= dnswire.HeaderLen && dnswire.ID(msg) == wantID && dnswire.SameQuestion(query, msg) {
			return msg, clock.Since(start), nil
		}
	}
}
