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
type streamTransport struct{ link[*streamConn] }

type streamConn struct {
	conn    net.Conn
	wmu     sync.Mutex
	wbuf    []byte // frames each write; guarded by wmu
	pending pendingSet
	done    chan struct{} // closed when the connection dies
	once    sync.Once
}

func newStream(addr netip.AddrPort, conf *tls.Config) *streamTransport {
	d := &tls.Dialer{Config: conf}
	t := &streamTransport{}
	t.dial = func(ctx context.Context) (*streamConn, tls.ConnectionState, error) {
		c, err := d.DialContext(ctx, "tcp", addr.String())
		if err != nil {
			return nil, tls.ConnectionState{}, err
		}
		sc := &streamConn{conn: c, done: make(chan struct{})}
		go sc.readLoop()
		return sc, c.(*tls.Conn).ConnectionState(), nil
	}
	return t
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
	limit := timeLeft(ctx, deadline)
	for attempt := 0; ; attempt++ {
		sc, err := t.get(ctx, expired, limit)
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

func (sc *streamConn) dead() bool {
	if sc == nil {
		return true
	}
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
