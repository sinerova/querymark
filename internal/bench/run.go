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
	// sidelineAfter consecutive lost queries drop a resolver from the
	// measurement phase.
	sidelineAfter = 10
	// characterizeConcurrency caps resolvers characterized at once.
	characterizeConcurrency = 32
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
	cfg.withDefaults()
	n := len(cfg.Resolvers)
	b := &bench{
		cfg:          cfg,
		transports:   make([]transport.Transport, n),
		consecLost:   make([]int, n),
		boot:         make(map[string]*bootEntry),
		charPacer:    &pacer{interval: cfg.Interval / 4},
		measurePacer: &pacer{interval: cfg.Interval},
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
	run := &Run{b: b, events: make(chan Event, 2*n+64), done: make(chan struct{})}
	b.events = run.events
	go func() {
		run.result, run.err = b.run(ctx)
		run.events <- DoneEvent{Result: run.result, Err: run.err}
		close(run.events)
		close(run.done)
	}()
	return run, nil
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

	charPacer, measurePacer *pacer

	mu         sync.Mutex // guards res and consecLost
	res        *Result
	consecLost []int

	bootMu sync.Mutex
	boot   map[string]*bootEntry

	lastAnswer atomic.Int64 // unix nanoseconds of the latest reply

	progressMu   sync.Mutex
	phaseStart   time.Time
	lastProgress time.Time
}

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
	sem := make(chan struct{}, characterizeConcurrency)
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
// so the cached test measures answers from cache.
func (b *bench) warmUp(ctx context.Context, live []int) {
	nd := min(b.cfg.Rounds, len(b.cfg.Domains))
	type job struct{ i, d int }
	jobs := make([]job, 0, len(live)*nd)
	for _, i := range live {
		for d := range nd {
			jobs = append(jobs, job{i, d})
		}
	}
	rand.Shuffle(len(jobs), func(x, y int) { jobs[x], jobs[y] = jobs[y], jobs[x] })
	sem := make(chan struct{}, b.cfg.MaxInFlight)
	var wg sync.WaitGroup
	var done atomic.Int64
	for _, j := range jobs {
		if b.charPacer.wait(ctx) != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			_, _, _ = b.exchange(ctx, j.i, b.cfg.Domains[j.d], dnswire.TypeA, false)
			b.progress(PhaseWarmUp, int(done.Add(1)), len(jobs))
		})
	}
	wg.Wait()
}

// measure runs the timed rounds. Each round queries every live resolver
// once per lookup kind, in a fresh random order, so that changing network
// conditions affect all resolvers alike.
func (b *bench) measure(ctx context.Context, live []int) error {
	mctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	b.lastAnswer.Store(time.Now().UnixNano())
	go b.watchdog(mctx, cancel)

	type job struct {
		i    int
		kind Kind
	}
	total := len(live) * len(Kinds) * b.cfg.Rounds
	var done atomic.Int64
	sem := make(chan struct{}, b.cfg.MaxInFlight)
	var wg sync.WaitGroup
	jobs := make([]job, 0, len(live)*len(Kinds))
rounds:
	for round := range b.cfg.Rounds {
		jobs = jobs[:0]
		for _, i := range live {
			for _, k := range Kinds {
				jobs = append(jobs, job{i, k})
			}
		}
		rand.Shuffle(len(jobs), func(x, y int) { jobs[x], jobs[y] = jobs[y], jobs[x] })
		for _, j := range jobs {
			if b.sidelined(j.i) {
				b.progress(PhaseMeasure, int(done.Add(1)), total)
				continue
			}
			if b.measurePacer.wait(mctx) != nil {
				break rounds
			}
			select {
			case sem <- struct{}{}:
			case <-mctx.Done():
				break rounds
			}
			name := b.queryName(j.kind, round)
			wg.Go(func() {
				defer func() { <-sem }()
				resp, rtt, err := b.exchange(mctx, j.i, name, dnswire.TypeA, false)
				if mctx.Err() != nil {
					return // cancelled, not lost: do not count it
				}
				b.record(mctx, j.i, j.kind, resp, rtt, err)
				b.progress(PhaseMeasure, int(done.Add(1)), total)
			})
		}
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := context.Cause(mctx); err != nil {
		return err // ErrConnectivityLost from the watchdog
	}
	// Every resolver going silent means the connection went down.
	for _, i := range live {
		if !b.sidelined(i) {
			return nil
		}
	}
	return ErrConnectivityLost
}

func (b *bench) queryName(k Kind, round int) string {
	d := b.cfg.Domains
	switch k {
	case Uncached:
		return randomLabel(12) + "." + d[rand.IntN(len(d))]
	case DotCom:
		return randomLabel(12) + ".com"
	}
	return d[round%min(b.cfg.Rounds, len(d))]
}

// watchdog aborts the run when nothing has answered for a while.
func (b *bench) watchdog(ctx context.Context, cancel context.CancelCauseFunc) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if time.Since(time.Unix(0, b.lastAnswer.Load())) > b.cfg.ConnectivityTimeout {
				cancel(ErrConnectivityLost)
				return
			}
		}
	}
}

func (b *bench) sidelined(i int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.res.Results[i].Status.Sidelined
}

func (b *bench) record(ctx context.Context, i int, k Kind, resp *dnswire.Response, rtt time.Duration, err error) {
	var sideline *Status
	b.mu.Lock()
	r := &b.res.Results[i]
	t := r.Timing(k)
	t.Sent++
	switch classify(resp, err) {
	case answered:
		t.Answered++
		t.Samples = append(t.Samples, ms(rtt))
		b.consecLost[i] = 0
		b.lastAnswer.Store(time.Now().UnixNano())
	case failed:
		t.Failed++
		b.consecLost[i] = 0
		b.lastAnswer.Store(time.Now().UnixNano())
	case lost:
		t.Lost++
		b.consecLost[i]++
		if b.consecLost[i] >= sidelineAfter && !r.Status.Sidelined {
			r.Status.Sidelined = true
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
	b.lastProgress = time.Time{}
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
	b.progressMu.Lock()
	if done < total && now.Sub(b.lastProgress) < progressEvery {
		b.progressMu.Unlock()
		return
	}
	b.lastProgress = now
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
