package bench

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/transport"
)

// outcome classifies one timed query.
type outcome int

const (
	answered outcome = iota // NOERROR or NXDOMAIN
	failed                  // a reply, but not a usable one
	lost                    // no reply in time, or the connection failed
)

// ask sends one query and parses the reply. Timed-out queries are retried
// once, since characterization should not misjudge a resolver over a
// single lost packet.
func (b *bench) ask(ctx context.Context, i int, name string, qtype dnswire.Type, do bool) (*dnswire.Response, error) {
	return b.askWithin(ctx, i, name, qtype, do, b.cfg.Timeout)
}

// askWithin is ask with a specific per-attempt timeout.
func (b *bench) askWithin(ctx context.Context, i int, name string, qtype dnswire.Type, do bool, timeout time.Duration) (*dnswire.Response, error) {
	var lastErr error
	for range 2 {
		if err := b.charPacer.wait(ctx); err != nil {
			return nil, err
		}
		resp, _, err := b.exchangeWithin(ctx, i, name, qtype, do, timeout)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// exchange sends one query to resolver i with the per-query timeout.
func (b *bench) exchange(ctx context.Context, i int, name string, qtype dnswire.Type, do bool) (*dnswire.Response, time.Duration, error) {
	return b.exchangeWithin(ctx, i, name, qtype, do, b.cfg.Timeout)
}

func (b *bench) exchangeWithin(ctx context.Context, i int, name string, qtype dnswire.Type, do bool, timeout time.Duration) (*dnswire.Response, time.Duration, error) {
	q := dnswire.Query{
		Name:    name,
		Type:    qtype,
		UDPSize: 1232,
		DO:      do,
		Pad:     b.res.Results[i].Resolver.Protocol.Encrypted(),
	}
	msg, err := q.Pack(nil)
	if err != nil {
		return nil, 0, err
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, rtt, err := b.transports[i].Exchange(qctx, msg)
	if err != nil {
		return nil, 0, err
	}
	resp, err := dnswire.Parse(raw)
	if err != nil {
		return nil, 0, errInvalidReply
	}
	return resp, rtt, nil
}

var errInvalidReply = errors.New("invalid reply")

// classify maps a timed query's result to an outcome.
func classify(resp *dnswire.Response, err error) outcome {
	switch {
	case errors.Is(err, errInvalidReply), errors.Is(err, transport.ErrMismatch):
		return failed
	case err != nil:
		return lost
	case resp.RCode == dnswire.RCodeSuccess, resp.RCode == dnswire.RCodeNameError:
		return answered
	}
	return failed
}

const labelChars = "abcdefghijklmnopqrstuvwxyz0123456789"

// randomLabel returns a random DNS label that no resolver can have cached.
func randomLabel(n int) string {
	var sb strings.Builder
	sb.Grow(n)
	for range n {
		sb.WriteByte(labelChars[rand.IntN(len(labelChars))])
	}
	return sb.String()
}

// randomTLD returns a random, certainly nonexistent top-level domain.
func randomTLD() string {
	var sb strings.Builder
	for range 12 {
		sb.WriteByte(labelChars[rand.IntN(26)])
	}
	return sb.String()
}

// pacer spaces events at least interval apart, across goroutines.
type pacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	if p.interval <= 0 {
		return ctx.Err()
	}
	p.mu.Lock()
	now := time.Now()
	if p.next.Before(now) {
		p.next = now
	}
	at := p.next
	p.next = p.next.Add(p.interval)
	p.mu.Unlock()
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
