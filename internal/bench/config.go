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
	DefaultInterval            = 20 * time.Millisecond
	DefaultTimeout             = 1500 * time.Millisecond
	DefaultMaxInFlight         = 128
	DefaultConnectivityTimeout = 20 * time.Second
	DefaultRebindZone          = "sslip.io"
	DefaultDNSSECBogus         = "dnssec-failed.org"
	DefaultDNSSECSigned        = "ietf.org"
)

// Config configures a benchmark run.
type Config struct {
	Resolvers []resolver.Resolver
	// Domains are the popular domains for the cached and uncached tests.
	// Default: the built-in list.
	Domains []string
	// Rounds is how many times each resolver is timed for each lookup kind.
	Rounds int
	// Interval is the pause between queries during measurement, across
	// all resolvers. Characterization and warm-up go four times faster.
	// Pacing keeps the benchmark from congesting the local network, which
	// would skew the very timings it measures.
	Interval time.Duration
	// Timeout is how long to wait for each reply.
	Timeout time.Duration
	// MaxInFlight caps concurrent outstanding queries.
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
	ErrNoConnectivity   = errors.New("no resolver answered: check the Internet connection")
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
