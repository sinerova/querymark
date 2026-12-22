package transport

import (
	"context"
	"crypto/tls"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/clock"
)

// dialTimeout limits a dial for a caller that sets no deadline.
const dialTimeout = 10 * time.Second

// conn is an encrypted connection that many queries share.
type conn interface {
	// dead reports whether the connection is of no more use. The zero
	// value stands for no connection, and is dead.
	dead() bool
	kill()
}

// link keeps one connection to a resolver open for all its queries, and
// replaces it when it dies.
type link[C conn] struct {
	dial func(ctx context.Context) (C, tls.ConnectionState, error)

	mu      sync.Mutex
	cur     C           // the latest connection
	dialing *attempt[C] // the dial in progress, or nil
	closed  bool
	recorder
}

// attempt is a dial in progress. conn and err are valid once done closes.
type attempt[C conn] struct {
	cancel context.CancelFunc
	done   chan struct{}
	conn   C
	err    error
}

// get returns the live connection. If there is none, it waits for a new one
// until ctx ends or expired fires.
//
// All the queries waiting share one dial, which has limit to finish, even if
// the query that started it gives up first. A handshake that stalls then
// costs only the queries caught waiting. Were they to dial in turn, each
// would find too little of its time left for a handshake, and the resolver
// would be lost for good.
func (l *link[C]) get(ctx context.Context, expired <-chan time.Time, limit time.Duration) (C, error) {
	var none C
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return none, ErrClosed
	}
	if c := l.cur; !c.dead() {
		l.mu.Unlock()
		return c, nil
	}
	d := l.dialing
	if d == nil {
		d = &attempt[C]{done: make(chan struct{})}
		var dctx context.Context
		dctx, d.cancel = context.WithTimeout(context.Background(), limit)
		l.dialing = d
		go l.connect(dctx, d)
	}
	l.mu.Unlock()
	select {
	case <-d.done:
		return d.conn, d.err
	case <-expired:
		return none, context.DeadlineExceeded
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

// connect carries out d.
func (l *link[C]) connect(ctx context.Context, d *attempt[C]) {
	defer d.cancel()
	start := clock.Now()
	c, state, err := l.dial(ctx)
	handshake := clock.Since(start)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		if err == nil {
			c.kill()
		}
		err = ErrClosed
	}
	if err == nil {
		l.record(tlsInfo(state, handshake))
		l.cur, d.conn = c, c
	}
	d.err = err
	l.dialing = nil
	close(d.done)
}

func (l *link[C]) Connect(ctx context.Context) (ConnInfo, error) {
	if _, err := l.get(ctx, nil, timeLeft(ctx, time.Time{})); err != nil {
		return ConnInfo{}, err
	}
	return l.Stats().Last, nil
}

func (l *link[C]) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.dialing != nil {
		l.dialing.cancel()
	}
	if !l.cur.dead() {
		l.cur.kill()
	}
	return nil
}

// timeLeft returns the time until ctx's deadline or deadline, whichever is
// earlier. A zero deadline means none.
func timeLeft(ctx context.Context, deadline time.Time) time.Duration {
	if dl, ok := ctx.Deadline(); ok && (deadline.IsZero() || dl.Before(deadline)) {
		deadline = dl
	}
	if deadline.IsZero() {
		return dialTimeout
	}
	return time.Until(deadline)
}
