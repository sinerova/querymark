package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/sinerova/querymark/internal/clock"
	"github.com/sinerova/querymark/internal/dnswire"
)

// DoQ error codes from RFC 9250 §4.3.
const (
	doqNoError          = 0x0
	doqRequestCancelled = 0x3
)

// doqTransport sends DNS over QUIC (RFC 9250): one QUIC connection per
// resolver, one bidirectional stream per query.
type doqTransport struct {
	addr netip.AddrPort
	tls  *tls.Config

	mu     sync.Mutex
	conn   *quic.Conn
	closed bool
	recorder
}

func newDoQ(addr netip.AddrPort, conf *tls.Config) *doqTransport {
	return &doqTransport{addr: addr, tls: conf}
}

var quicConfig = &quic.Config{
	HandshakeIdleTimeout: 10 * time.Second,
	MaxIdleTimeout:       30 * time.Second,
}

func (t *doqTransport) Connect(ctx context.Context) (ConnInfo, error) {
	if _, err := t.connection(ctx); err != nil {
		return ConnInfo{}, err
	}
	return t.Stats().Last, nil
}

func (t *doqTransport) connection(ctx context.Context) (*quic.Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	if t.conn != nil && t.conn.Context().Err() == nil {
		return t.conn, nil
	}
	start := clock.Now()
	conn, err := quic.DialAddr(ctx, addrString(t.addr), t.tls, quicConfig)
	if err != nil {
		return nil, err
	}
	t.record(tlsInfo(conn.ConnectionState().TLS, clock.Since(start)))
	t.conn = conn
	return conn, nil
}

func (t *doqTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	// Frame a copy of the query in a single allocation, and clear its ID
	// as RFC 9250 §4.2.1 requires.
	framed, err := appendFramed(make([]byte, 0, 2+len(query)), query)
	if err != nil {
		return nil, 0, err
	}
	dnswire.SetID(framed[2:], 0)
	for attempt := 0; ; attempt++ {
		conn, err := t.connection(ctx)
		if err != nil {
			return nil, 0, err
		}
		resp, rtt, err := t.exchange(ctx, conn, framed)
		// Retry once if the connection timed out or was closed by the
		// server while idle.
		if err != nil && attempt == 0 && ctx.Err() == nil && conn.Context().Err() != nil {
			continue
		}
		return resp, rtt, err
	}
}

// exchange sends one framed query on a new stream of conn.
func (t *doqTransport) exchange(ctx context.Context, conn *quic.Conn, framed []byte) ([]byte, time.Duration, error) {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, 0, err
	}
	stop := context.AfterFunc(ctx, func() {
		stream.CancelRead(doqRequestCancelled)
		stream.CancelWrite(doqRequestCancelled)
	})
	defer stop()
	// Always release the receive side when done, even if the server sends FIN
	// separately from the response payload or an error occurs before ctx ends.
	defer stream.CancelRead(doqNoError)
	start := clock.Now()
	if _, err := stream.Write(framed); err != nil {
		stream.CancelWrite(doqRequestCancelled)
		return nil, 0, ctxErr(ctx, err)
	}
	// Closing the send side tells the server the query is complete.
	if err := stream.Close(); err != nil {
		stream.CancelWrite(doqRequestCancelled)
		return nil, 0, ctxErr(ctx, err)
	}
	resp, err := readFramed(stream)
	at := clock.Now()
	if err != nil {
		return nil, 0, ctxErr(ctx, err)
	}
	if !dnswire.SameQuestion(framed[2:], resp) {
		return nil, 0, ErrMismatch
	}
	return resp, at.Sub(start), nil
}

// ctxErr prefers the context's error, so cancelled streams report a
// timeout rather than a QUIC stream error.
func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (t *doqTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.conn == nil {
		return nil
	}
	err := t.conn.CloseWithError(doqNoError, "")
	var appErr *quic.ApplicationError
	if errors.As(err, &appErr) {
		return nil
	}
	return err
}
