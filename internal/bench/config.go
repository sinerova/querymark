package bench

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/sinerova/querymark/data"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/transport"
)

// Defaults for Config fields left zero.
const (
	DefaultRounds              = 50
	DefaultInterval            = 2 * time.Millisecond
	DefaultTimeout             = 1500 * time.Millisecond
	DefaultMaxInFlight         = 128
	DefaultConnectivityTimeout = 20 * time.Second
	DefaultRebindZone          = "sslip.io"
	DefaultDNSSECBogus         = "dnssec-failed.org"
	DefaultDNSSECSigned        = "ietf.org"
)

// Pacing limits. They are variables so that tests can change them while
// no run is in progress.
var (
	// minResolverGap paces warm-up and measurement queries to any one
	// resolver: they go out a pass over all the resolvers apart, and a pass
	// takes at least this long. That keeps each resolver to about 20
	// queries a second, however many share the interval.
	minResolverGap = 50 * time.Millisecond
	// dnssecTimeoutFloor is the least time the DNSSEC test waits for a
	// reply.
	dnssecTimeoutFloor = 5 * time.Second
)

// Config configures a benchmark run.
type Config struct {
	Resolvers []resolver.Resolver
	// Domains are the popular domains for the cached and uncached tests.
	// Default: the built-in list.
	Domains []string
	// Rounds is how many times each resolver is timed for each lookup kind.
	Rounds int
	// Interval is the minimum gap between queries during measurement,
	// across all resolvers. Characterization and warm-up go four times
	// faster. With few resolvers a per-resolver limit sets the pace
	// instead, of about 20 warm-up or measurement queries a second to
	// each. Pacing keeps the benchmark from congesting the local network,
	// which would skew the very timings it measures. A negative Interval
	// turns pacing off, and the per-resolver limit with it.
	Interval time.Duration
	// Timeout is how long to wait for each reply.
	Timeout time.Duration
	// MaxInFlight caps concurrent outstanding queries during warm-up and
	// measurement, and the number of resolvers characterized at once.
	MaxInFlight int
	// DNSSEC enables the DNSSEC validation test.
	DNSSEC bool
	// RebindZone is an sslip.io-style zone that answers names like
	// "10-0-0-1.<zone>" with the address encoded in the first label.
	RebindZone string
	// DNSSECBogus is a name with a deliberately broken DNSSEC signature;
	// DNSSECSigned is a validly signed name.
	DNSSECBogus, DNSSECSigned string
	// ConnectivityTimeout aborts the run when no resolver has answered for
	// this long.
	ConnectivityTimeout time.Duration
	// Transport configures connections (tests use it to trust a test CA).
	Transport transport.Options
	// Bootstrap resolves the host names of encrypted resolvers given by
	// name. Default: the system resolver.
	Bootstrap func(ctx context.Context, host string) ([]netip.Addr, error)
}

// Errors that end a run early.
var (
	ErrNoResolvers      = errors.New("no resolvers to benchmark")
	ErrNoConnectivity   = errors.New("no resolver gave a usable answer: check the Internet connection")
	ErrConnectivityLost = errors.New("lost Internet connectivity during the benchmark")
)

func (c *Config) withDefaults() {
	if len(c.Domains) == 0 {
		c.Domains = data.Domains()
	}
	if c.Rounds <= 0 {
		c.Rounds = DefaultRounds
	}
	if c.Interval < 0 {
		c.Interval = 0
	} else if c.Interval == 0 {
		c.Interval = DefaultInterval
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.MaxInFlight <= 0 {
		c.MaxInFlight = DefaultMaxInFlight
	}
	if c.RebindZone == "" {
		c.RebindZone = DefaultRebindZone
	}
	if c.DNSSECBogus == "" {
		c.DNSSECBogus = DefaultDNSSECBogus
	}
	if c.DNSSECSigned == "" {
		c.DNSSECSigned = DefaultDNSSECSigned
	}
	if c.ConnectivityTimeout <= 0 {
		c.ConnectivityTimeout = DefaultConnectivityTimeout
	}
	if c.Bootstrap == nil {
		c.Bootstrap = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
}

// characterizeEstimate allows for characterization in Estimate. Timeouts
// rather than pacing bound it: a resolver that answers some checks but not
// others takes longest.
const characterizeEstimate = 10 * time.Second

// Estimate is a rough upper bound on how long a run of resolvers takes
// with the given rounds and interval (zero or negative: no pacing), using
// the built-in domains. Warm-up and measurement are paced, so they
// dominate large runs.
func Estimate(resolvers, rounds int, interval time.Duration) time.Duration {
	domains := min(rounds, len(data.Domains()))
	warm := time.Duration(resolvers*domains) * spacing(interval/4, resolvers)
	measure := time.Duration(resolvers*len(Kinds)*rounds) * spacing(interval, resolvers)
	return characterizeEstimate + warm + measure
}
