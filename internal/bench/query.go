package bench

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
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

// ask sends one characterization query and parses the reply. It hedges
// against a lost packet, since characterization should not misjudge a
// resolver over one: if no reply has come within the query timeout, a
// second attempt goes out while the first stays in flight, and the first
// reply wins. Both share a deadline of twice the query timeout.
func (b *bench) ask(ctx context.Context, i int, name string, qtype dnswire.Type, do bool) (*dnswire.Response, error) {
	return b.askWithin(ctx, i, name, qtype, do, 2*b.cfg.Timeout)
}

// askWithin is ask with a specific overall deadline.
func (b *bench) askWithin(ctx context.Context, i int, name string, qtype dnswire.Type, do bool, limit time.Duration) (*dnswire.Response, error) {
	if err := b.charPacer.wait(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel() // abandons an attempt still in flight

	type result struct {
		resp *dnswire.Response
		err  error
	}
	results := make(chan result, 2)
	attempt := func() {
		resp, err := b.lookup(ctx, i, name, qtype, do)
		results <- result{resp, err}
	}
	go attempt()
	hedge := time.NewTimer(b.cfg.Timeout)
	defer hedge.Stop()

	var err error
	running := 1
	for running > 0 {
		select {
		case <-hedge.C:
			running++
			go func() {
				if err := b.charPacer.wait(ctx); err != nil {
					results <- result{err: err}
					return
				}
				attempt()
			}()
		case r := <-results:
			running--
			if r.err == nil {
				return r.resp, nil
			}
			// A reply's error, such as an invalid reply, says more
			// than a timeout.
			if err == nil || errors.Is(err, context.DeadlineExceeded) {
				err = r.err
			}
		}
	}
	return nil, err
}

// lookup sends one query to resolver i and parses the reply.
func (b *bench) lookup(ctx context.Context, i int, name string, qtype dnswire.Type, do bool) (*dnswire.Response, error) {
	raw, _, err := b.exchange(ctx, i, dnswire.Query{Name: name, Type: qtype, DO: do}, nil, 0)
	if err != nil {
		return nil, err
	}
	resp, err := dnswire.Parse(raw)
	if err != nil {
		return nil, errInvalidReply
	}
	return resp, nil
}

// timed sends one warm-up or measurement query to resolver i with the
// query timeout, packing it into buf, and returns the reply's response
// code. It validates the reply exactly as lookup does, but without the
// allocations of a parsed Response.
func (b *bench) timed(ctx context.Context, i int, name string, buf []byte) (dnswire.RCode, time.Duration, error) {
	raw, rtt, err := b.exchange(ctx, i, dnswire.Query{Name: name, Type: dnswire.TypeA}, buf, b.cfg.Timeout)
	if err != nil {
		return 0, 0, err
	}
	// A computer that slept with the query under way reads the reply when
	// it wakes. It came too late, by however long the sleep was.
	if rtt > b.cfg.Timeout {
		return 0, 0, context.DeadlineExceeded
	}
	rcode, err := dnswire.CheckRCode(raw)
	if err != nil {
		return 0, 0, errInvalidReply
	}
	return rcode, rtt, nil
}

// exchange packs q into buf, with the EDNS(0) options every query uses,
// and exchanges it with resolver i. A positive timeout limits the
// exchange as well as ctx.
func (b *bench) exchange(ctx context.Context, i int, q dnswire.Query, buf []byte, timeout time.Duration) ([]byte, time.Duration, error) {
	q.UDPSize = 1232
	q.Pad = b.res.Results[i].Resolver.Protocol.Encrypted()
	msg, err := q.Pack(buf)
	if err != nil {
		return nil, 0, err
	}
	tr := b.transports[i]
	if timeout <= 0 {
		return tr.Exchange(ctx, msg)
	}
	// Timed queries are the hot path: let a transport that can time out
	// by itself spare deriving a context for each.
	if te, ok := tr.(transport.TimeoutExchanger); ok {
		return te.ExchangeTimeout(ctx, msg, timeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return tr.Exchange(ctx, msg)
}

var errInvalidReply = errors.New("invalid reply")

// classify maps a timed query's result to an outcome.
func classify(rcode dnswire.RCode, err error) outcome {
	switch {
	case errors.Is(err, errInvalidReply), errors.Is(err, transport.ErrMismatch), errors.Is(err, transport.ErrHTTP):
		return failed
	case err != nil:
		return lost
	case rcode == dnswire.RCodeSuccess, rcode == dnswire.RCodeNameError:
		return answered
	}
	return failed
}

const labelChars = "abcdefghijklmnopqrstuvwxyz0123456789"

// randomName returns a random n-character label under zone: a name that
// no resolver can have cached. It allocates only the result.
func randomName(n int, zone string) string {
	var sb strings.Builder
	sb.Grow(n + 1 + len(zone))
	for range n {
		sb.WriteByte(labelChars[rand.IntN(len(labelChars))])
	}
	sb.WriteByte('.')
	sb.WriteString(zone)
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
