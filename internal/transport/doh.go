package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/sinerova/querymark/internal/clock"
	"github.com/sinerova/querymark/internal/dnswire"
)

// dohTransport sends DNS over HTTPS (RFC 8484) as POST requests, preferring
// HTTP/2 so all queries share one connection. Connections are dialed to the
// resolver's pinned address, so bootstrap lookups are never timed.
type dohTransport struct {
	url    string
	tr     *http.Transport
	client *http.Client

	mu     sync.Mutex
	closed bool
	recorder
}

// probeQuery is sent by Connect to open the HTTPS connection.
var probeQuery = func() []byte {
	msg, err := dnswire.Query{Name: ".", Type: dnswire.TypeNS, UDPSize: 1232}.Pack(nil)
	if err != nil {
		panic(err)
	}
	return msg
}()

func newDoH(addr netip.AddrPort, url string, conf *tls.Config) *dohTransport {
	tr := &http.Transport{
		Proxy: nil, // always connect directly
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addrString(addr))
		},
		TLSClientConfig:     conf,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	return &dohTransport{url: url, tr: tr, client: &http.Client{Transport: tr}}
}

func (t *dohTransport) Connect(ctx context.Context) (ConnInfo, error) {
	before := t.Stats().Connects
	if _, _, err := t.Exchange(ctx, probeQuery); err != nil {
		return ConnInfo{}, err
	}
	s := t.Stats()
	if s.Connects == before {
		return ConnInfo{}, nil // an existing connection was reused
	}
	return s.Last, nil
}

// connTrace captures connection setup for one request. Its callbacks may
// run on the dialing goroutine, hence the lock.
type connTrace struct {
	mu        sync.Mutex
	dialStart time.Time
	newConn   bool
	info      ConnInfo
	gotConn   time.Time
}

func (c *connTrace) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		ConnectStart: func(string, string) {
			c.mu.Lock()
			c.dialStart = clock.Now()
			c.mu.Unlock()
		},
		TLSHandshakeDone: func(cs tls.ConnectionState, err error) {
			if err != nil {
				return
			}
			c.mu.Lock()
			c.newConn = true
			c.info = tlsInfo(cs, clock.Since(c.dialStart))
			c.mu.Unlock()
		},
		GotConn: func(httptrace.GotConnInfo) {
			c.mu.Lock()
			c.gotConn = clock.Now()
			c.mu.Unlock()
		},
	}
}

func (t *dohTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, 0, ErrClosed
	}
	// Send a copy: the HTTP client may still read the request body after
	// Do returns, when a request is cancelled, and Exchange must not hold
	// on to the caller's buffer.
	msg := slices.Clone(query)
	dnswire.SetID(msg, 0) // RFC 8484 §4.1: use ID 0 for cache friendliness
	var trace connTrace
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace.clientTrace()),
		http.MethodPost, t.url, bytes.NewReader(msg))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	reqStart := clock.Now()
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMessage+1))
	resp.Body.Close()
	end := clock.Now()
	trace.mu.Lock()
	start, newConn, info := trace.gotConn, trace.newConn, trace.info
	trace.mu.Unlock()
	if newConn {
		t.record(info)
	}
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("%w: %s", ErrHTTP, resp.Status)
	}
	if len(body) > maxMessage || !dnswire.SameQuestion(msg, body) {
		return nil, 0, ErrMismatch
	}
	if start.IsZero() {
		start = reqStart
	}
	return body, end.Sub(start), nil
}

func (t *dohTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.tr.CloseIdleConnections()
	return nil
}
