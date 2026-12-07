// Package transport sends DNS queries to a resolver over plain UDP (with a
// TCP fallback), DNS over TLS, DNS over HTTPS or DNS over QUIC, and times
// them.
//
// Every transport keeps one connection (or socket) per resolver and reuses
// it, as a browser or operating system would. Round-trip times never
// include connection setup: handshakes are timed and reported separately
// through Stats.
package transport

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/resolver"
)

// Transport exchanges DNS messages with one resolver. Implementations are
// safe for concurrent use.
type Transport interface {
	// Connect establishes the transport's connection if it uses one, so
	// the first Exchange is not delayed by a handshake. Exchange connects
	// on demand, so calling Connect is optional.
	Connect(ctx context.Context) (ConnInfo, error)
	// Exchange sends query and waits for the matching response. The
	// transport sets the message ID itself. rtt runs from sending the
	// query to receiving the response and excludes connection setup.
	Exchange(ctx context.Context, query []byte) (resp []byte, rtt time.Duration, err error)
	// Stats returns connection counters and handshake times so far.
	Stats() ConnStats
	// Close releases the connection.
	Close() error
}

// ConnInfo describes an established connection.
type ConnInfo struct {
	Handshake  time.Duration `json:"handshake"`             // TCP+TLS or QUIC setup time
	TLSVersion string        `json:"tls_version,omitempty"` // e.g. "TLS 1.3"
	ALPN       string        `json:"alpn,omitempty"`        // e.g. "h2", "doq"
	Resumed    bool          `json:"resumed,omitempty"`     // TLS session resumption
}

// ConnStats are a transport's connection-level counters.
type ConnStats struct {
	Connects   int             // connections established
	Handshakes []time.Duration // setup time of each connection
	Last       ConnInfo        // most recent connection
}

// Options configures transports.
type Options struct {
	// TLSConfig is cloned for TLS and QUIC connections. ServerName and
	// NextProtos are always overwritten. Tests use it to trust a test CA.
	TLSConfig *tls.Config
}

// Errors returned by Exchange.
var (
	ErrClosed   = errors.New("transport: closed")
	ErrMismatch = errors.New("transport: response does not match query")
)

// errConnLost means the connection died while a query was in flight; the
// query may be retried on a new connection.
var errConnLost = errors.New("transport: connection lost")

// maxMessage caps responses read from streams and HTTP bodies.
const maxMessage = 65535

// New returns a transport for r. r must have an address: resolvers given by
// name have to be bootstrapped first.
func New(r resolver.Resolver, opts Options) (Transport, error) {
	ap := r.AddrPort()
	if !ap.IsValid() {
		return nil, fmt.Errorf("transport: %s has no address (not bootstrapped)", r.Spec())
	}
	switch r.Protocol {
	case resolver.UDP4, resolver.UDP6:
		return newUDP(ap), nil
	case resolver.DoT:
		return newStream(ap, tlsConfig(opts, r.ServerName(), nil)), nil
	case resolver.DoH:
		return newDoH(ap, r.URL(), tlsConfig(opts, r.ServerName(), nil)), nil
	case resolver.DoQ:
		return newDoQ(ap, tlsConfig(opts, r.ServerName(), []string{"doq"})), nil
	}
	return nil, fmt.Errorf("transport: unsupported protocol %q", r.Protocol)
}

func tlsConfig(opts Options, serverName string, protos []string) *tls.Config {
	c := &tls.Config{}
	if opts.TLSConfig != nil {
		c = opts.TLSConfig.Clone()
	}
	c.ServerName = serverName
	c.NextProtos = protos
	if c.MinVersion == 0 {
		c.MinVersion = tls.VersionTLS12
	}
	if c.ClientSessionCache == nil {
		c.ClientSessionCache = tls.NewLRUClientSessionCache(4)
	}
	return c
}

func tlsInfo(cs tls.ConnectionState, handshake time.Duration) ConnInfo {
	return ConnInfo{
		Handshake:  handshake,
		TLSVersion: tls.VersionName(cs.Version),
		ALPN:       cs.NegotiatedProtocol,
		Resumed:    cs.DidResume,
	}
}

// recorder accumulates ConnStats.
type recorder struct {
	mu sync.Mutex
	s  ConnStats
}

func (r *recorder) record(info ConnInfo) {
	r.mu.Lock()
	r.s.Connects++
	r.s.Handshakes = append(r.s.Handshakes, info.Handshake)
	r.s.Last = info
	r.mu.Unlock()
}

func (r *recorder) Stats() ConnStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.s
	s.Handshakes = slices.Clone(s.Handshakes)
	return s
}

// pending is an in-flight query on a multiplexed connection.
type pending struct {
	query []byte
	ch    chan reply // buffered, capacity 1
}

type reply struct {
	msg []byte
	at  time.Time
}

// pendingSet tracks in-flight queries by message ID.
type pendingSet struct {
	mu sync.Mutex
	m  map[uint16]*pending
}

// add registers a copy of query under a fresh random ID, which it writes
// into the copy.
func (s *pendingSet) add(query []byte) (uint16, *pending) {
	msg := slices.Clone(query)
	p := &pending{query: msg, ch: make(chan reply, 1)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = make(map[uint16]*pending)
	}
	for {
		id := uint16(rand.Uint32())
		if _, used := s.m[id]; !used {
			dnswire.SetID(msg, id)
			s.m[id] = p
			return id, p
		}
	}
}

func (s *pendingSet) remove(id uint16) {
	s.mu.Lock()
	delete(s.m, id)
	s.mu.Unlock()
}

// deliver hands msg to the query waiting for its ID, if the question
// matches. It reports whether the message was claimed.
func (s *pendingSet) deliver(msg []byte, at time.Time) bool {
	id := dnswire.ID(msg)
	s.mu.Lock()
	p := s.m[id]
	if p == nil || !dnswire.SameQuestion(p.query, msg) {
		s.mu.Unlock()
		return false
	}
	delete(s.m, id)
	s.mu.Unlock()
	p.ch <- reply{msg: slices.Clone(msg), at: at}
	return true
}

// writeFramed writes msg with the 2-byte length prefix used by DNS over
// TCP, TLS and QUIC, in a single Write.
func writeFramed(w io.Writer, msg []byte) error {
	if len(msg) > maxMessage {
		return fmt.Errorf("transport: message too large (%d bytes)", len(msg))
	}
	buf := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(buf, uint16(len(msg)))
	copy(buf[2:], msg)
	_, err := w.Write(buf)
	return err
}

// readFramed reads one length-prefixed DNS message.
func readFramed(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func truncated(msg []byte) bool { return len(msg) > 2 && msg[2]&0x02 != 0 }

func addrString(ap netip.AddrPort) string { return ap.String() }
