package transport

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/clock"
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
	wbuf    []byte // frames each write; guarded by wmu
	pending pendingSet
	done    chan struct{} // closed when the connection dies
	once    sync.Once
}

func newStream(addr netip.AddrPort, conf *tls.Config) *streamTransport {
	return &streamTransport{addr: addr, tls: conf}
}

func (t *streamTransport) Connect(ctx context.Context) (ConnInfo, error) {
	_, err := t.connection(ctx, time.Time{})
	if err != nil {
		return ConnInfo{}, err
	}
	return t.Stats().Last, nil
}

// connection returns the live connection, dialing a new one if needed by
// deadline, if it is not zero, as well as before ctx ends.
func (t *streamTransport) connection(ctx context.Context, deadline time.Time) (*streamConn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	if t.cur != nil && !t.cur.dead() {
		return t.cur, nil
	}
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	start := clock.Now()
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
	t.record(tlsInfo(tc.ConnectionState(), clock.Since(start)))
	sc := &streamConn{conn: tc, done: make(chan struct{})}
	go sc.readLoop()
	t.cur = sc
	return sc, nil
}

var _ TimeoutExchanger = (*streamTransport)(nil)

func (t *streamTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	return t.exchange(ctx, query, nil, time.Time{})
}

// ExchangeTimeout waits on a pooled timer rather than a context deadline,
// as the UDP transport does.
func (t *streamTransport) ExchangeTimeout(ctx context.Context, query []byte, timeout time.Duration) ([]byte, time.Duration, error) {
	deadline := time.Now().Add(timeout)
	timer := getTimer(timeout)
	defer putTimer(timer)
	return t.exchange(ctx, query, timer.C, deadline)
}

// exchange sends query and waits for the reply until ctx ends or, if
// expired is not nil, until it fires, which means deadline has passed.
func (t *streamTransport) exchange(ctx context.Context, query []byte, expired <-chan time.Time, deadline time.Time) ([]byte, time.Duration, error) {
	for attempt := 0; ; attempt++ {
		sc, err := t.connection(ctx, deadline)
		if err != nil {
			return nil, 0, err
		}
		resp, rtt, err := sc.exchange(ctx, query, expired, deadline)
		// A server may close an idle connection just as we use it. Retry
		// once on a fresh connection; the retry's time is what counts.
		if errors.Is(err, errConnLost) && attempt == 0 && ctx.Err() == nil && (deadline.IsZero() || time.Now().Before(deadline)) {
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
	// Read whole TLS records at once rather than each length prefix and
	// message separately.
	r := bufio.NewReaderSize(sc.conn, 4096)
	for {
		msg, err := readFramed(r)
		if err != nil {
			return
		}
		sc.pending.deliver(msg, clock.Now(), false)
	}
}

// exchange sends query on sc and waits for the reply, as
// streamTransport.exchange does.
func (sc *streamConn) exchange(ctx context.Context, query []byte, expired <-chan time.Time, deadline time.Time) ([]byte, time.Duration, error) {
	id, p := sc.pending.add(query)
	// The write must not outlast the earlier deadline; zero means none.
	if dl, ok := ctx.Deadline(); ok && (deadline.IsZero() || dl.Before(deadline)) {
		deadline = dl
	}
	sc.wmu.Lock()
	_ = sc.conn.SetWriteDeadline(deadline)
	start := clock.Now()
	var err error
	if sc.wbuf, err = appendFramed(sc.wbuf[:0], p.query); err == nil {
		_, err = sc.conn.Write(sc.wbuf)
	}
	sc.wmu.Unlock()
	if err != nil {
		sc.pending.remove(id, p)
		sc.kill()
		return nil, 0, errConnLost
	}
	select {
	case <-p.done:
		msg, at := p.reply()
		return msg, at.Sub(start), nil
	case <-sc.done:
		// The reader may have delivered just before the connection died.
		select {
		case <-p.done:
			msg, at := p.reply()
			return msg, at.Sub(start), nil
		default:
		}
		sc.pending.remove(id, p)
		return nil, 0, errConnLost
	case <-expired:
		sc.pending.remove(id, p)
		return nil, 0, context.DeadlineExceeded
	case <-ctx.Done():
		sc.pending.remove(id, p)
		return nil, 0, ctx.Err()
	}
}
