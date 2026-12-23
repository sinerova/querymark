package bench

import (
	"context"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/stats"
	"github.com/sinerova/querymark/internal/transport"
)

const (
	// sidelineAfter consecutive lost queries, spanning at least a quarter
	// of the connectivity timeout, drop a resolver from the measurement
	// phase.
	sidelineAfter = 10
	// progressEvery throttles progress events.
	progressEvery = 100 * time.Millisecond
)

// Run is a benchmark in progress.
type Run struct {
	b      *bench
	events chan Event
	done   chan struct{}
	result *Result
	err    error
}

// Start begins a benchmark. The caller must receive from Events until it
// is closed; the last event is a DoneEvent. Cancel ctx to stop early, in
// which case the partial result is still delivered.
func Start(ctx context.Context, cfg Config) (*Run, error) {
	if len(cfg.Resolvers) == 0 {
		return nil, ErrNoResolvers
	}
	b := newBench(cfg)
	run := &Run{b: b, events: b.events, done: make(chan struct{})}
	go func() {
		run.result, run.err = b.run(ctx)
		run.events <- DoneEvent{Result: run.result, Err: run.err}
		close(run.events)
		close(run.done)
	}()
	return run, nil
}

// newBench prepares a benchmark of cfg's resolvers.
func newBench(cfg Config) *bench {
	cfg.withDefaults()
	n := len(cfg.Resolvers)
	var connect time.Duration
	if cfg.Interval > 0 {
		connect = connectGap
	}
	b := &bench{
		cfg:          cfg,
		events:       make(chan Event, 2*n+64),
		transports:   make([]transport.Transport, n),
		streaks:      make([]streak, n),
		sidelined:    make([]atomic.Bool, n),
		boot:         make(map[string]*bootEntry),
		charPacer:    newPacer(cfg.Interval / 4),
		connectPacer: newPacer(connect),
		res: &Result{
			Started: time.Now(),
			Settings: Settings{
				Rounds:   cfg.Rounds,
				Interval: cfg.Interval,
				Timeout:  cfg.Timeout,
				DNSSEC:   cfg.DNSSEC,
				Domains:  len(cfg.Domains),
			},
			Results: make([]ResolverResult, n),
		},
	}
	for i, r := range cfg.Resolvers {
		b.res.Results[i] = ResolverResult{Resolver: r, Status: Status{State: StatePending}}
	}
	return b
}

// Benchmark runs a benchmark to completion, discarding events.
func Benchmark(ctx context.Context, cfg Config) (*Result, error) {
	run, err := Start(ctx, cfg)
	if err != nil {
		return nil, err
	}
	for range run.Events() {
	}
	return run.Wait()
}

// Events returns the run's event channel.
func (r *Run) Events() <-chan Event { return r.events }

// Wait blocks until the run ends and returns its result. The result is
// non-nil even on error, holding whatever was measured.
func (r *Run) Wait() (*Result, error) {
	<-r.done
	return r.result, r.err
}

// Snapshot returns a copy of the results so far, with statistics computed.
// It is safe to call at any time, e.g. to refresh a live display.
func (r *Run) Snapshot() *Result { return r.b.snapshot() }

type bench struct {
	cfg        Config
	events     chan Event
	transports []transport.Transport

	// charPacer spaces characterization queries; connectPacer spaces
	// connections to encrypted resolvers.
	charPacer, connectPacer *pacer

	mu      sync.Mutex // guards res and streaks
	res     *Result
	streaks []streak
	// sidelined mirrors each resolver's Status.Sidelined, set under mu,
	// for the measurement loop to read without it.
	sidelined []atomic.Bool

	bootMu sync.Mutex
	boot   map[string]*bootEntry

	answering atomic.Bool // set by each reply, cleared by the watchdog

	progressMu sync.Mutex // guards phaseStart and serializes progress events
	phaseStart time.Time
	// progressDue is when the next progress event may go out, in
	// monotonic nanoseconds since clockStart; zero means at once. Workers
	// read it without progressMu, since most find it is not yet time.
	progressDue atomic.Int64
}

// clockStart anchors the monotonic times kept as integers.
var clockStart = time.Now()

func (b *bench) run(ctx context.Context) (*Result, error) {
	defer b.closeTransports()

	b.phase(ctx, PhaseCharacterize)
	b.characterizeAll(ctx)
	if ctx.Err() != nil {
		return b.finish(ctx.Err())
	}
	live := b.usable()
	if len(live) == 0 {
		return b.finish(ErrNoConnectivity)
	}

	b.phase(ctx, PhaseWarmUp)
	b.warmUp(ctx, live)
	if ctx.Err() != nil {
		return b.finish(ctx.Err())
	}

	b.phase(ctx, PhaseMeasure)
	err := b.measure(ctx, live)
	return b.finish(err)
}

func (b *bench) characterizeAll(ctx context.Context) {
	n := len(b.res.Results)
	sem := make(chan struct{}, b.cfg.MaxInFlight)
	var wg sync.WaitGroup
	var done atomic.Int64
	for i := range n {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			st := b.characterize(ctx, i)
			if ctx.Err() != nil {
				return
			}
			b.mu.Lock()
			b.res.Results[i].Status = st
			b.mu.Unlock()
			b.send(ctx, StatusEvent{Index: i, Status: st})
			b.progress(PhaseCharacterize, int(done.Add(1)), n)
		})
	}
	wg.Wait()
}

// usable returns the indices of resolvers that can be measured.
func (b *bench) usable() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	var live []int
	for i, r := range b.res.Results {
		if r.Status.State == StateOK {
			live = append(live, i)
		}
	}
	return live
}

// warmUp looks up every domain the cached test will use once per resolver,
// so the cached test measures answers from cache. It goes four times
// faster than measurement, with the same limit for each resolver.
func (b *bench) warmUp(ctx context.Context, live []int) {
	domains := b.cfg.Domains[:min(b.cfg.Rounds, len(b.cfg.Domains))]
	total := len(live) * len(domains)
	var done atomic.Int64
	d := b.dispatch(ctx, spacing(b.cfg.Interval/4, len(live)), func(job, dnswire.RCode, time.Duration, error) {
		b.progress(PhaseWarmUp, int(done.Add(1)), total)
	})
	defer d.close()
	order := slices.Clone(live)
	for _, name := range domains {
		shuffle(order)
		for _, i := range order {
			if !d.send(ctx, job{i: i, name: name}) {
				return
			}
		}
	}
}

// measure runs the timed rounds. Each round sends every live resolver one
// lookup of each kind: one kind to all the resolvers, then the next, with
// kinds and resolvers in a fresh random order each round. Changing network
// conditions so affect all resolvers alike, and a resolver's own queries
// are a whole pass over the others apart.
func (b *bench) measure(ctx context.Context, live []int) error {
	mctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go b.watchdog(mctx, cancel)

	b.mu.Lock()
	for _, i := range live {
		for _, k := range Kinds {
			b.res.Results[i].Timing(k).Samples = make([]float64, 0, b.cfg.Rounds)
		}
	}
	b.mu.Unlock()

	total := len(live) * len(Kinds) * b.cfg.Rounds
	var done atomic.Int64
	d := b.dispatch(mctx, 0, func(j job, rcode dnswire.RCode, rtt time.Duration, err error) {
		if mctx.Err() != nil {
			return // cancelled, not lost: do not count it
		}
		b.record(mctx, j.i, j.kind, rcode, rtt, err)
		b.progress(PhaseMeasure, int(done.Add(1)), total)
	})
	order, kinds := slices.Clone(live), slices.Clone(Kinds)
rounds:
	for round := range b.cfg.Rounds {
		shuffle(order)
		shuffle(kinds)
		// Pace for the resolvers still measured, so that sidelining
		// some does not speed up the queries to the rest.
		d.interval = spacing(b.cfg.Interval, b.active(live))
		for _, k := range kinds {
			for _, i := range order {
				if b.sidelined[i].Load() {
					b.progress(PhaseMeasure, int(done.Add(1)), total)
					continue
				}
				if !d.send(mctx, job{i: i, kind: k, name: b.queryName(k, round)}) {
					break rounds
				}
			}
		}
	}
	d.close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := context.Cause(mctx); err != nil {
		return err // ErrConnectivityLost from the watchdog
	}
	// Every resolver going silent means the connection went down.
	if b.active(live) > 0 {
		return nil
	}
	return ErrConnectivityLost
}

func (b *bench) queryName(k Kind, round int) string {
	d := b.cfg.Domains
	switch k {
	case Uncached:
		return randomName(12, d[rand.IntN(len(d))])
	case DotCom:
		return randomName(12, "com")
	}
	return d[round%min(b.cfg.Rounds, len(d))]
}

// watchdog aborts the run when nothing has answered for a while. It counts
// its own ticks rather than the time since the last answer, because the
// connection is not lost when the computer sleeps during a run.
func (b *bench) watchdog(ctx context.Context, cancel context.CancelCauseFunc) {
	const tick = time.Second
	t := time.NewTicker(tick)
	defer t.Stop()
	var silent time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if b.answering.Swap(false) {
				silent = 0
				continue
			}
			if silent += tick; silent >= b.cfg.ConnectivityTimeout {
				cancel(ErrConnectivityLost)
				return
			}
		}
	}
}

// active counts the resolvers in live that are not sidelined.
func (b *bench) active(live []int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, i := range live {
		if !b.res.Results[i].Status.Sidelined {
			n++
		}
	}
	return n
}

// streak is a resolver's current run of lost queries.
type streak struct {
	lost  int
	since time.Time // when the first of them was found lost
}

// lose counts a query found lost at now. It reports whether the streak has
// grown long enough, both in queries and in time, to sideline the
// resolver. A passing outage, however many queries it costs at a fast
// pace, is not reason enough to give up on one.
func (s *streak) lose(now time.Time, span time.Duration) bool {
	if s.lost == 0 {
		s.since = now
	}
	s.lost++
	return s.lost >= sidelineAfter && now.Sub(s.since) >= span
}

func (b *bench) record(ctx context.Context, i int, k Kind, rcode dnswire.RCode, rtt time.Duration, err error) {
	now := time.Now()
	var sideline *Status
	b.mu.Lock()
	r := &b.res.Results[i]
	t := r.Timing(k)
	t.Sent++
	switch classify(rcode, err) {
	case answered:
		t.Answered++
		t.Samples = append(t.Samples, ms(rtt))
		b.streaks[i] = streak{}
		b.answering.Store(true)
	case failed:
		t.Failed++
		b.streaks[i] = streak{}
		b.answering.Store(true)
	case lost:
		t.Lost++
		if b.streaks[i].lose(now, b.cfg.ConnectivityTimeout/4) && !r.Status.Sidelined {
			r.Status.Sidelined = true
			b.sidelined[i].Store(true)
			st := r.Status
			sideline = &st
		}
	}
	b.mu.Unlock()
	if sideline != nil {
		b.send(ctx, StatusEvent{Index: i, Status: *sideline})
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// finish completes the result: connection statistics, summaries, end time.
func (b *bench) finish(err error) (*Result, error) {
	for i, tr := range b.transports {
		if tr == nil {
			continue
		}
		s := tr.Stats()
		hs := make([]float64, len(s.Handshakes))
		for j, h := range s.Handshakes {
			hs[j] = ms(h)
		}
		b.mu.Lock()
		b.res.Results[i].Conn = Conn{
			Connects:   s.Connects,
			Handshake:  stats.Summarize(hs),
			TLSVersion: s.Last.TLSVersion,
			ALPN:       s.Last.ALPN,
		}
		b.mu.Unlock()
	}
	b.mu.Lock()
	b.res.Finished = time.Now()
	if err != nil {
		b.res.Interrupted = true
		b.res.Error = err.Error()
	}
	b.mu.Unlock()
	b.send(context.Background(), PhaseEvent{Phase: PhaseDone})
	return b.snapshot(), err
}

func (b *bench) closeTransports() {
	for _, tr := range b.transports {
		if tr != nil {
			_ = tr.Close()
		}
	}
}

// snapshot deep-copies the result and computes summaries on the copy.
func (b *bench) snapshot() *Result {
	b.mu.Lock()
	res := *b.res
	res.Results = slices.Clone(b.res.Results)
	for i := range res.Results {
		r := &res.Results[i]
		if r.Status.Rebinding.Results != nil {
			r.Status.Rebinding.Results = slices.Clone(r.Status.Rebinding.Results)
		}
		if r.Status.DNSSEC != nil {
			d := *r.Status.DNSSEC
			r.Status.DNSSEC = &d
		}
		for _, k := range Kinds {
			t := r.Timing(k)
			t.Samples = slices.Clone(t.Samples)
		}
	}
	b.mu.Unlock()

	for i := range res.Results {
		r := &res.Results[i]
		for _, k := range Kinds {
			t := r.Timing(k)
			t.Summary = stats.Summarize(t.Samples)
		}
	}
	return &res
}

func (b *bench) phase(ctx context.Context, p Phase) {
	b.progressMu.Lock()
	b.phaseStart = time.Now()
	b.progressDue.Store(0)
	b.progressMu.Unlock()
	b.send(ctx, PhaseEvent{Phase: p})
}

// send delivers an important event, waiting for room unless ctx ends.
func (b *bench) send(ctx context.Context, ev Event) {
	select {
	case b.events <- ev:
	case <-ctx.Done():
	}
}

// progress sends a throttled, droppable progress event.
func (b *bench) progress(p Phase, done, total int) {
	now := time.Now()
	t := int64(now.Sub(clockStart))
	// Most calls come too soon after the last event: turn them away
	// without contending for the lock.
	if done < total && t < b.progressDue.Load() {
		return
	}
	b.progressMu.Lock()
	if done < total && t < b.progressDue.Load() {
		b.progressMu.Unlock()
		return
	}
	b.progressDue.Store(t + int64(progressEvery))
	elapsed := now.Sub(b.phaseStart)
	b.progressMu.Unlock()
	var remaining time.Duration
	if done > 0 && done < total {
		remaining = time.Duration(float64(elapsed) / float64(done) * float64(total-done))
	}
	select {
	case b.events <- ProgressEvent{Phase: p, Done: done, Total: total, Elapsed: elapsed, Remaining: remaining}:
	default:
	}
}
