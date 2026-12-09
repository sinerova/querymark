package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// streamTransport sends DNS over TLS (RFC 7858) on one persistent
// connection, pipelining queries and matching out-of-order responses by
// ID. If the server closes the connection, the next query reconnects.
type streamTransport struct {
	addr netip.AddrPort
	tls  *tls.Config

	mu     sync.Mutex
	cur    *streamConn
	closed bool
	recorder
}

type streamConn struct {
	conn    net.Conn
	wmu     sync.Mutex
	pending pendingSet
	done    chan struct{} // closed when the connection dies
	once    sync.Once
}

func newStream(addr netip.AddrPort, conf *tls.Config) *streamTransport {
	return &streamTransport{addr: addr, tls: conf}
}

func (t *streamTransport) Connect(ctx context.Context) (ConnInfo, error) {
	_, err := t.connection(ctx)
	if err != nil {
		return ConnInfo{}, err
	}
	return t.Stats().Last, nil
}

// connection returns the live connection, dialing a new one if needed.
func (t *streamTransport) connection(ctx context.Context) (*streamConn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	if t.cur != nil && !t.cur.dead() {
		return t.cur, nil
	}
	start := time.Now()
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", addrString(t.addr))
	if err != nil {
		return nil, err
	}
	tc := tls.Client(raw, t.tls)
	if err := tc.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	t.record(tlsInfo(tc.ConnectionState(), time.Since(start)))
	sc := &streamConn{conn: tc, done: make(chan struct{})}
	go sc.readLoop()
	t.cur = sc
	return sc, nil
}

func (t *streamTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	for attempt := 0; ; attempt++ {
		sc, err := t.connection(ctx)
		if err != nil {
			return nil, 0, err
		}
		resp, rtt, err := sc.exchange(ctx, query)
		// A server may close an idle connection just as we use it. Retry
		// once on a fresh connection; the retry's time is what counts.
		if errors.Is(err, errConnLost) && attempt == 0 && ctx.Err() == nil {
			continue
		}
		return resp, rtt, err
	}
}

func (t *streamTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.cur != nil {
		t.cur.kill()
	}
	return nil
}

func (sc *streamConn) dead() bool {
	select {
	case <-sc.done:
		return true
	default:
		return false
	}
}

func (sc *streamConn) kill() {
	sc.once.Do(func() {
		close(sc.done)
		sc.conn.Close()
	})
}

func (sc *streamConn) readLoop() {
	defer sc.kill()
	for {
		msg, err := readFramed(sc.conn)
		if err != nil {
			return
		}
		sc.pending.deliver(msg, time.Now())
	}
}

func (sc *streamConn) exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	id, p := sc.pending.add(query)
	defer sc.pending.remove(id)
	sc.wmu.Lock()
	if dl, ok := ctx.Deadline(); ok {
		_ = sc.conn.SetWriteDeadline(dl)
	} else {
		_ = sc.conn.SetWriteDeadline(time.Time{})
	}
	start := time.Now()
	err := writeFramed(sc.conn, p.query)
	sc.wmu.Unlock()
	if err != nil {
		sc.kill()
		return nil, 0, errConnLost
	}
	select {
	case r := <-p.ch:
		return r.msg, r.at.Sub(start), nil
	case <-sc.done:
		// The reader may have delivered just before the connection died.
		select {
		case r := <-p.ch:
			return r.msg, r.at.Sub(start), nil
		default:
		}
		return nil, 0, errConnLost
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}
