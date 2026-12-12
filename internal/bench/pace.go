package bench

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/dnswire"
)

// maxLag is how far behind its schedule a paced sender catches up.
const maxLag = 10 * time.Millisecond

// schedule spaces events interval apart on an absolute timeline, so that
// timer overshoot does not slow the long-run rate: an event up to maxLag
// late goes at once. After a longer stall, such as the computer sleeping,
// the schedule restarts from now rather than bursting to catch up. A zero
// interval means no pacing.
type schedule struct {
	interval time.Duration
	next     time.Time
}

// delay claims the next slot and returns how long after now it starts.
func (s *schedule) delay(now time.Time) time.Duration {
	if s.interval <= 0 {
		return 0
	}
	if now.Sub(s.next) > maxLag {
		s.next = now
	}
	d := s.next.Sub(now)
	s.next = s.next.Add(s.interval)
	return d
}

// pacer is a schedule that many goroutines can wait on at once, each for
// a slot of its own.
type pacer struct {
	mu sync.Mutex
	s  schedule
}

func newPacer(interval time.Duration) *pacer {
	return &pacer{s: schedule{interval: interval}}
}

// wait blocks until the caller's slot or until ctx ends.
func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	d := p.s.delay(time.Now())
	p.mu.Unlock()
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

// job is one warm-up or measurement query.
type job struct {
	i    int // resolver index
	kind Kind
	name string
}

// dispatcher sends paced queries to a pool of MaxInFlight workers. It is
// open loop: each query goes out on schedule without waiting for earlier
// replies, so a slow or silent resolver does not hold up the others. A
// dispatcher is driven by one goroutine, which lets it reuse one timer.
type dispatcher struct {
	schedule
	timer *time.Timer
	jobs  chan job
	wg    sync.WaitGroup
}

// dispatch starts a dispatcher's workers. Each calls done with the outcome
// of a job.
func (b *bench) dispatch(ctx context.Context, interval time.Duration, done func(j job, rcode dnswire.RCode, rtt time.Duration, err error)) *dispatcher {
	d := &dispatcher{schedule: schedule{interval: interval}, jobs: make(chan job)}
	for range b.cfg.MaxInFlight {
		d.wg.Go(func() {
			// Each worker waits on a Done channel of its own: one shared
			// by them all would have them contend for its lock.
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			buf := make([]byte, 0, 512) // packs each query; room for any
			for j := range d.jobs {
				rcode, rtt, err := b.timed(ctx, j.i, j.name, buf)
				done(j, rcode, rtt, err)
			}
		})
	}
	return d
}

// send waits for the next slot, then hands j to a worker. It reports false
// if ctx ended first.
func (d *dispatcher) send(ctx context.Context, j job) bool {
	if wait := d.delay(time.Now()); wait > 0 {
		if d.timer == nil {
			d.timer = time.NewTimer(wait)
		} else {
			d.timer.Reset(wait)
		}
		select {
		case <-d.timer.C:
		case <-ctx.Done():
			d.timer.Stop()
			return false
		}
	}
	select {
	case d.jobs <- j:
		return true
	case <-ctx.Done():
		return false
	}
}

// close waits for the jobs sent to finish.
func (d *dispatcher) close() {
	if d.timer != nil {
		d.timer.Stop()
	}
	close(d.jobs)
	d.wg.Wait()
}

// spacing returns the gap between queries spread over n resolvers: base,
// widened if need be so that each resolver's own queries stay
// minResolverGap apart. A zero base means no pacing.
func spacing(base time.Duration, n int) time.Duration {
	if base <= 0 {
		return 0
	}
	return max(base, minResolverGap/time.Duration(max(n, 1)))
}

func shuffle[T any](s []T) {
	rand.Shuffle(len(s), func(i, j int) { s[i], s[j] = s[j], s[i] })
}
