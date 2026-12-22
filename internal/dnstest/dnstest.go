// Package dnstest provides fake DNS resolvers for tests: a scriptable
// resolver behaviour and servers that expose it over UDP, DNS over TLS, DNS
// over HTTPS and DNS over QUIC on the loopback interface.
package dnstest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/sinerova/querymark/internal/clock"
	"github.com/sinerova/querymark/internal/dnswire"
)

// ServerName is the name in the test certificate.
const ServerName = "dns.test"

// RebindZone is the zone whose first label encodes the IP to answer with,
// sslip.io style: "10-0-0-1.rebind.test" -> 10.0.0.1, "fd00--1.rebind.test" -> fd00::1.
const RebindZone = "rebind.test"

// Resolver is a scriptable fake recursive resolver.
type Resolver struct {
	// The fields configure the resolver and must be set before it serves:
	// its handler reads them on other goroutines. Use SetDropEvery to
	// change behavior while it serves.

	Latency   time.Duration
	DropEvery int // drop every Nth query; 0 never drops

	// Known maps lower-case names (no trailing dot) to the address to answer.
	Known map[string]netip.Addr
	// Hijack, if valid, is returned for names that do not exist, as an
	// ISP that redirects NXDOMAIN to an ad server would.
	Hijack netip.Addr
	// Refuse answers every query with REFUSED.
	Refuse bool
	// NoRecursion answers with RA clear and no answers, like an
	// authoritative-only server.
	NoRecursion bool
	// Validate makes the resolver behave like a DNSSEC validator: names
	// containing "dnssec-failed" get SERVFAIL, and names containing
	// "signed" get the AD bit.
	Validate bool
	// ValidateDelay is extra latency for names containing "dnssec-failed",
	// as a validator spends fetching keys before giving up.
	ValidateDelay time.Duration
	// FilterRebind removes private and loopback addresses from answers,
	// as rebinding protection does.
	FilterRebind bool

	queries   atomic.Int64
	dropEvery atomic.Int64 // set by SetDropEvery; overrides DropEvery when > 0
}

// Queries returns how many queries the resolver has received.
func (r *Resolver) Queries() int64 { return r.queries.Load() }

// SetDropEvery makes the resolver drop every nth query from now on. Unlike
// setting DropEvery, it is safe while the resolver serves.
func (r *Resolver) SetDropEvery(n int) { r.dropEvery.Store(int64(n)) }

// Handle answers query, returning nil to drop it.
func (r *Resolver) Handle(query []byte) []byte {
	n := r.queries.Add(1)
	// time.Sleep goes by Go's own clock, whose steps on Windows can cut a
	// sleep short.
	for start := clock.Now(); clock.Since(start) < r.Latency; {
		time.Sleep(r.Latency - clock.Since(start))
	}
	every := int64(r.DropEvery)
	if d := r.dropEvery.Load(); d > 0 {
		every = d
	}
	if every > 0 && n%every == 0 {
		return nil
	}
	name, _, ok := dnswire.QuestionName(query)
	if !ok {
		return nil
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	opts := dnswire.ReplyOptions{TTL: 300}
	switch {
	case r.Refuse:
		opts.RCode = dnswire.RCodeRefused
		opts.NoRecursion = true
	case r.NoRecursion:
		opts.NoRecursion = true
	case r.Validate && strings.Contains(name, "dnssec-failed"):
		time.Sleep(r.ValidateDelay)
		opts.RCode = dnswire.RCodeServerFailure
	default:
		ip, found := r.lookup(name)
		switch {
		case found && r.FilterRebind && (ip.IsPrivate() || ip.IsLoopback()):
			// Filtered: answer with no records.
		case found:
			opts.IPs = []netip.Addr{ip}
			opts.AuthenticData = r.Validate && strings.Contains(name, "signed")
		case r.Hijack.IsValid():
			opts.IPs = []netip.Addr{r.Hijack}
		default:
			opts.RCode = dnswire.RCodeNameError
		}
	}
	resp, err := dnswire.Reply(query, opts)
	if err != nil {
		return nil
	}
	return resp
}

func (r *Resolver) lookup(name string) (netip.Addr, bool) {
	if ip, ok := r.Known[name]; ok {
		return ip, true
	}
	label, ok := strings.CutSuffix(name, "."+RebindZone)
	if !ok || strings.Contains(label, ".") {
		return netip.Addr{}, false
	}
	if ip, err := netip.ParseAddr(strings.ReplaceAll(label, "-", ".")); err == nil {
		return ip, true
	}
	if ip, err := netip.ParseAddr(strings.ReplaceAll(label, "-", ":")); err == nil {
		return ip, true
	}
	return netip.Addr{}, false
}

// UDP serves h on a loopback UDP port until the test ends.
func UDP(t testing.TB, h func([]byte) []byte) netip.AddrPort {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return serveUDP(t, pc, h)
}

// UDPAndTCP serves udp over UDP and tcp over TCP, on one port, until the
// test ends.
func UDPAndTCP(t testing.TB, udp, tcp func([]byte) []byte) netip.AddrPort {
	t.Helper()
	// A port free for one may be in use for the other or, on Windows,
	// reserved. Windows reserves runs of hundreds and hands out ports in
	// order, so asking it for another could take as many tries.
	for range 100 {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(49152+mrand.IntN(1<<16-49152)))
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			continue
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			pc.Close()
			continue
		}
		serveTCP(t, ln, tcp)
		return serveUDP(t, pc, udp)
	}
	t.Fatal("found no port free for both UDP and TCP")
	return netip.AddrPort{}
}

func serveUDP(t testing.TB, pc net.PacketConn, h func([]byte) []byte) netip.AddrPort {
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue
			}
			q := append([]byte(nil), buf[:n]...)
			go func() {
				if resp := h(q); resp != nil {
					_, _ = pc.WriteTo(resp, from)
				}
			}()
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).AddrPort()
}

// DoT serves h over DNS over TLS until the test ends. Use ClientTLS to
// trust the server.
func DoT(t testing.TB, h func([]byte) []byte) netip.AddrPort {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS(nil))
	if err != nil {
		t.Fatal(err)
	}
	return serveTCP(t, ln, h)
}

func serveTCP(t testing.TB, ln net.Listener, h func([]byte) []byte) netip.AddrPort {
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveStream(conn, h)
		}
	}()
	return ln.Addr().(*net.TCPAddr).AddrPort()
}

func serveStream(conn net.Conn, h func([]byte) []byte) {
	defer conn.Close()
	var wmu sync.Mutex
	for {
		q, err := readFramed(conn)
		if err != nil {
			return
		}
		go func() {
			if resp := h(q); resp != nil {
				wmu.Lock()
				_, _ = conn.Write(framed(resp))
				wmu.Unlock()
			}
		}()
	}
}

// DoH serves h over DNS over HTTPS (HTTP/2) at /dns-query until the test
// ends. A dropped query leaves the request hanging until the client gives
// up.
func DoH(t testing.TB, h func([]byte) []byte) netip.AddrPort {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/dns-query" || req.Method != http.MethodPost {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		q, err := io.ReadAll(req.Body)
		if err != nil {
			return
		}
		resp := h(q)
		if resp == nil {
			<-req.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(resp)
	}))
	srv.EnableHTTP2 = true
	srv.TLS = serverTLS([]string{"h2", "http/1.1"})
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).AddrPort()
}

// DoQ serves h over DNS over QUIC until the test ends.
func DoQ(t testing.TB, h func([]byte) []byte) netip.AddrPort {
	t.Helper()
	ln, err := quic.ListenAddr("127.0.0.1:0", serverTLS([]string{"doq"}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept(context.Background())
			if err != nil {
				return
			}
			go func() {
				for {
					stream, err := conn.AcceptStream(context.Background())
					if err != nil {
						return
					}
					go func() {
						defer stream.Close()
						q, err := readFramed(stream)
						if err != nil {
							return
						}
						if resp := h(q); resp != nil {
							_, _ = stream.Write(framed(resp))
						} else {
							// Stay silent until the client gives up.
							<-stream.Context().Done()
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().(*net.UDPAddr).AddrPort()
}

func framed(msg []byte) []byte {
	return append([]byte{byte(len(msg) >> 8), byte(len(msg))}, msg...)
}

func readFramed(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, int(hdr[0])<<8|int(hdr[1]))
	_, err := io.ReadFull(r, msg)
	return msg, err
}

var (
	certOnce sync.Once
	cert     tls.Certificate
	certPool *x509.CertPool
)

func testCert() (tls.Certificate, *x509.CertPool) {
	certOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			panic(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: ServerName},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			BasicConstraintsValid: true,
			IsCA:                  true,
			DNSNames:              []string{ServerName},
			IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			panic(err)
		}
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			panic(err)
		}
		cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
		certPool = x509.NewCertPool()
		certPool.AddCert(leaf)
	})
	return cert, certPool
}

func serverTLS(protos []string) *tls.Config {
	c, _ := testCert()
	return &tls.Config{Certificates: []tls.Certificate{c}, NextProtos: protos, MinVersion: tls.VersionTLS12}
}

// ClientTLS returns a client TLS config that trusts the test servers.
func ClientTLS() *tls.Config {
	_, pool := testCert()
	return &tls.Config{RootCAs: pool}
}
