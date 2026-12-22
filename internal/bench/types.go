// Package bench is Querymark's benchmark engine. It characterizes each
// resolver (is it alive, does it redirect nonexistent names, does it block
// DNS rebinding, does it validate DNSSEC), warms its cache, then measures
// cached, uncached and dotcom lookups in paced, interleaved rounds.
//
// The engine has no user interface. Callers start a Run, read its Events
// for live progress, call Snapshot for live statistics, and Wait for the
// final Result. The CLI and the GUI are both thin layers over this.
package bench

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

// Kind is a category of timed lookup.
type Kind int

// The three lookup kinds, as in GRC's DNS Benchmark.
const (
	// Cached looks up a popular domain the resolver has in its cache.
	Cached Kind = iota
	// Uncached looks up a random name under a popular domain, forcing the
	// resolver to ask that domain's authoritative servers.
	Uncached
	// DotCom looks up a random .com name, forcing the resolver to ask the
	// .com top-level domain servers.
	DotCom
)

// Kinds lists all lookup kinds in display order.
var Kinds = []Kind{Cached, Uncached, DotCom}

func (k Kind) String() string {
	switch k {
	case Cached:
		return "cached"
	case Uncached:
		return "uncached"
	case DotCom:
		return "dotcom"
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// State summarizes whether a resolver can be benchmarked.
type State string

// Resolver states.
const (
	StatePending     State = "pending"      // not characterized yet
	StateOK          State = "ok"           // answers queries
	StateDead        State = "dead"         // never answered
	StateRefused     State = "refused"      // actively refuses queries
	StateNoRecursion State = "no-recursion" // answers, but does not resolve
	StateInvalid     State = "invalid"      // answers with unusable replies
	StateError       State = "error"        // could not connect (TLS, bootstrap, routing)
)

// Describe returns a sentence describing the state, in the style of GRC's
// status messages.
func (s State) Describe() string {
	switch s {
	case StatePending:
		return "Not tested yet."
	case StateOK:
		return "DNS service is available and working."
	case StateDead:
		return "DNS queries are not being answered here."
	case StateRefused:
		return "DNS queries are being actively refused."
	case StateNoRecursion:
		return "DNS lookup is not offered by this server."
	case StateInvalid:
		return "The server returned invalid replies."
	case StateError:
		return "Could not connect to this server."
	}
	return string(s)
}

// Status is the outcome of characterizing one resolver.
type Status struct {
	State State `json:"state"`
	// Detail explains an error state, e.g. a TLS certificate problem.
	Detail string `json:"detail,omitempty"`
	// Sidelined is set when the resolver stopped answering during the
	// measurement phase and was dropped from it.
	Sidelined bool      `json:"sidelined,omitempty"`
	Redirects Redirects `json:"redirects"`
	Rebinding Rebinding `json:"rebinding"`
	// DNSSEC is nil unless DNSSEC testing was enabled.
	DNSSEC *DNSSEC `json:"dnssec,omitempty"`
}

// Describe returns a sentence describing the status, ending in its detail if
// it has any.
func (s Status) Describe() string {
	text := s.State.Describe()
	if s.Detail != "" {
		text = strings.TrimSuffix(text, ".") + ": " + s.Detail + "."
	}
	return text
}

// Redirects records whether lookups of nonexistent names are answered with
// an address (NXDOMAIN hijacking), usually an ISP's search or ad page.
type Redirects struct {
	Tested bool `json:"tested"`
	// BadDomains: names under a nonexistent top-level domain.
	BadDomains bool `json:"bad_domains,omitempty"`
	// DotCom: nonexistent .com names.
	DotCom bool `json:"dotcom,omitempty"`
	// WWW: nonexistent www. names, which some ISPs redirect selectively.
	WWW bool `json:"www,omitempty"`
	// NeverAnswers: the resolver never replies for nonexistent names.
	NeverAnswers bool `json:"never_answers,omitempty"`
	// To is an address the resolver redirected to.
	To netip.Addr `json:"to,omitzero"`
}

// Any reports whether any kind of redirection was seen.
func (r Redirects) Any() bool { return r.BadDomains || r.DotCom || r.WWW }

// Rebinding records whether the resolver refuses to return private and
// loopback addresses for public names, which protects local networks from
// DNS rebinding attacks.
type Rebinding struct {
	Tested bool `json:"tested"`
	// Unknown is set when the test could not run, e.g. because the test
	// zone was unreachable.
	Unknown bool           `json:"unknown,omitempty"`
	Results []RebindResult `json:"results,omitempty"`
}

// RebindResult is the outcome for one private address.
type RebindResult struct {
	Target  netip.Addr `json:"target"`
	Blocked bool       `json:"blocked"`
}

// Protected reports whether every private address was blocked.
func (r Rebinding) Protected() bool {
	if !r.Tested || r.Unknown || len(r.Results) == 0 {
		return false
	}
	for _, x := range r.Results {
		if !x.Blocked {
			return false
		}
	}
	return true
}

// Blocked counts the private addresses that were blocked.
func (r Rebinding) Blocked() int {
	n := 0
	for _, x := range r.Results {
		if x.Blocked {
			n++
		}
	}
	return n
}

// DNSSEC records whether the resolver validates DNSSEC.
type DNSSEC struct {
	// RejectsBogus: SERVFAIL for a name with a deliberately broken
	// signature. This is what protects users.
	RejectsBogus bool `json:"rejects_bogus"`
	// SetsAD: the Authenticated Data bit for a validly signed name.
	SetsAD bool `json:"sets_ad"`
	// Unknown: the resolver never replied about the broken name, so
	// whether it validates could not be determined.
	Unknown bool `json:"unknown,omitempty"`
}

// Validates reports whether the resolver rejects forged answers.
func (d *DNSSEC) Validates() bool { return d != nil && d.RejectsBogus }

// NotValidating reports whether the resolver was seen to accept a forged
// answer. It is false when the test did not run or was inconclusive.
func (d *DNSSEC) NotValidating() bool { return d != nil && !d.Unknown && !d.RejectsBogus }

// Timing holds the measurements for one lookup kind.
type Timing struct {
	Sent     int `json:"sent"`
	Answered int `json:"answered"` // NOERROR or NXDOMAIN in time
	Failed   int `json:"failed"`   // SERVFAIL, REFUSED, HTTP errors or malformed replies
	Lost     int `json:"lost"`     // no reply within the timeout
	// Summary of the round-trip times of answered queries, in ms. Its
	// fields are flattened into the Timing's JSON.
	stats.Summary
	// Samples are the answered round-trip times in ms, in order.
	Samples []float64 `json:"samples,omitempty"`
}

// Reliability is the fraction of queries answered.
func (t Timing) Reliability() float64 {
	if t.Sent == 0 {
		return 0
	}
	return float64(t.Answered) / float64(t.Sent)
}

// Conn describes the connections made to an encrypted resolver.
type Conn struct {
	Connects int `json:"connects"`
	// Handshake summarizes connection setup times in ms.
	Handshake  stats.Summary `json:"handshake"`
	TLSVersion string        `json:"tls_version,omitempty"`
	ALPN       string        `json:"alpn,omitempty"`
}

// ResolverResult is everything measured for one resolver.
type ResolverResult struct {
	Resolver resolver.Resolver `json:"resolver"`
	Status   Status            `json:"status"`
	Conn     Conn              `json:"conn"`
	Cached   Timing            `json:"cached"`
	Uncached Timing            `json:"uncached"`
	DotCom   Timing            `json:"dotcom"`
}

// Timing returns the timing for kind.
func (r *ResolverResult) Timing(k Kind) *Timing {
	switch k {
	case Uncached:
		return &r.Uncached
	case DotCom:
		return &r.DotCom
	}
	return &r.Cached
}

// Reliability is the fraction of all timed queries that were answered.
func (r *ResolverResult) Reliability() float64 {
	sent, answered := 0, 0
	for _, k := range Kinds {
		t := r.Timing(k)
		sent += t.Sent
		answered += t.Answered
	}
	if sent == 0 {
		return 0
	}
	return float64(answered) / float64(sent)
}

// Measured reports whether the resolver produced any timings.
func (r *ResolverResult) Measured() bool { return r.Cached.N > 0 }

// Settings records how a run was configured.
type Settings struct {
	Rounds   int           `json:"rounds"`
	Interval time.Duration `json:"interval"`
	Timeout  time.Duration `json:"timeout"`
	DNSSEC   bool          `json:"dnssec"`
	Domains  int           `json:"domains"`
}

// Result is the outcome of a benchmark run.
type Result struct {
	Started  time.Time        `json:"started"`
	Finished time.Time        `json:"finished,omitzero"`
	Settings Settings         `json:"settings"`
	Results  []ResolverResult `json:"results"`
	// Interrupted is set when the run was cancelled or lost connectivity
	// before finishing; the results are partial.
	Interrupted bool   `json:"interrupted,omitempty"`
	Error       string `json:"error,omitempty"`
}

// Stopped reports whether the run was stopped, rather than finished or cut
// short by a failure.
func (r *Result) Stopped() bool { return r.Error == context.Canceled.Error() }

// Phase is a stage of a run.
type Phase string

// Run phases, in order.
const (
	PhaseCharacterize Phase = "characterize"
	PhaseWarmUp       Phase = "warm-up"
	PhaseMeasure      Phase = "measure"
	PhaseDone         Phase = "done"
)

// Event is sent on a Run's event channel.
type Event interface{ event() }

// PhaseEvent announces a new phase.
type PhaseEvent struct{ Phase Phase }

// StatusEvent reports a resolver's characterization, or its sidelining.
type StatusEvent struct {
	Index  int // index into Result.Results
	Status Status
}

// ProgressEvent reports progress within a phase. Progress events are
// dropped rather than delayed when the consumer falls behind.
type ProgressEvent struct {
	Phase       Phase
	Done, Total int
	Elapsed     time.Duration
	// Remaining is an estimate for the current phase.
	Remaining time.Duration
}

// DoneEvent is the last event of a run.
type DoneEvent struct {
	Result *Result
	Err    error
}

func (PhaseEvent) event()    {}
func (StatusEvent) event()   {}
func (ProgressEvent) event() {}
func (DoneEvent) event()     {}
