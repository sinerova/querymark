package transport

import (
	"context"
	"crypto/tls"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type fakeConn struct{ killed atomic.Bool }

func (c *fakeConn) dead() bool { return c == nil || c.killed.Load() }
func (c *fakeConn) kill()      { c.killed.Store(true) }

// handshake returns a link whose dials take 30 ms. The first stalls dials
// get no answer at all. It also returns a count of the dials.
func handshake(stalls int32) (*link[*fakeConn], *atomic.Int32) {
	dials := new(atomic.Int32)
	return &link[*fakeConn]{dial: func(ctx context.Context) (*fakeConn, tls.ConnectionState, error) {
		answer := time.After(30 * time.Millisecond)
		if dials.Add(1) <= stalls {
			answer = nil
		}
		select {
		case <-answer:
			return new(fakeConn), tls.ConnectionState{}, nil
		case <-ctx.Done():
			return nil, tls.ConnectionState{}, ctx.Err()
		}
	}}, dials
}

// TestStalledHandshake checks that a handshake that gets no answer fails
// only the queries caught waiting for it. A handshake here takes longer
// than the gap between queries, so queries that dialed one after another
// would never catch up.
func TestStalledHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, dials := handshake(1)
		defer l.Close()
		const queries, gap, timeout = 100, 10 * time.Millisecond, 200 * time.Millisecond
		var failed atomic.Int32
		var wg sync.WaitGroup
		for range queries {
			wg.Go(func() {
				if _, err := l.get(t.Context(), time.After(timeout), timeout); err != nil {
					failed.Add(1)
				}
			})
			time.Sleep(gap)
		}
		wg.Wait()
		if n, waiting := failed.Load(), int32(timeout/gap)+1; n > waiting {
			t.Errorf("%d of %d queries failed, want at most the %d sent during the stall", n, queries, waiting)
		}
		if n := dials.Load(); n != 2 {
			t.Errorf("dialed %d times, want 2", n)
		}
	})
}

// TestDialOutlivesItsQuery checks that a dial goes on for the queries still
// waiting when the one that started it gives up.
func TestDialOutlivesItsQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, dials := handshake(0)
		defer l.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		defer cancel()
		go l.get(ctx, nil, time.Second)
		synctest.Wait()
		if _, err := l.get(t.Context(), nil, time.Second); err != nil || dials.Load() != 1 {
			t.Errorf("err = %v after %d dials, want the connection from the first", err, dials.Load())
		}
	})
}

// TestCloseEndsDial checks that closing a link ends a dial in progress.
func TestCloseEndsDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := handshake(1)
		time.AfterFunc(10*time.Millisecond, func() { l.Close() })
		start := time.Now()
		if _, err := l.get(t.Context(), nil, time.Minute); err != ErrClosed {
			t.Errorf("err = %v, want %v", err, ErrClosed)
		}
		if d := time.Since(start); d != 10*time.Millisecond {
			t.Errorf("the query waited %v, want until the link closed after 10ms", d)
		}
	})
}
