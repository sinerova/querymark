package transport

import (
	"context"
	"crypto/tls"
	"net/netip"
	"os"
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

func init() {
	// quic-go warns on stderr when it cannot enlarge socket buffers; the
	// benchmark's traffic is far too light for that to matter.
	const setting = "QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING"
	if os.Getenv(setting) == "" {
		os.Setenv(setting, "true")
	}
}

// doqTransport sends DNS over QUIC (RFC 9250): one QUIC connection per
// resolver, one bidirectional stream per query.
type doqTransport struct{ link[quicConn] }

type quicConn struct{ *quic.Conn }

func (c quicConn) dead() bool { return c.Conn == nil || c.Context().Err() != nil }
func (c quicConn) kill()      { _ = c.CloseWithError(doqNoError, "") }

var quicConfig = &quic.Config{
	HandshakeIdleTimeout: 10 * time.Second,
	MaxIdleTimeout:       30 * time.Second,
}

func newDoQ(addr netip.AddrPort, conf *tls.Config) *doqTransport {
	t := &doqTransport{}
	t.dial = func(ctx context.Context) (quicConn, tls.ConnectionState, error) {
		c, err := quic.DialAddr(ctx, addr.String(), conf, quicConfig)
		if err != nil {
			return quicConn{}, tls.ConnectionState{}, err
		}
		return quicConn{c}, c.ConnectionState().TLS, nil
	}
	return t
}

func (t *doqTransport) Exchange(ctx context.Context, query []byte) ([]byte, time.Duration, error) {
	// Frame a copy of the query in a single allocation, and clear its ID
	// as RFC 9250 §4.2.1 requires.
	framed, err := appendFramed(make([]byte, 0, 2+len(query)), query)
	if err != nil {
		return nil, 0, err
	}
	dnswire.SetID(framed[2:], 0)
	limit := timeLeft(ctx, time.Time{})
	for attempt := 0; ; attempt++ {
		conn, err := t.get(ctx, nil, limit)
		if err != nil {
			return nil, 0, err
		}
		resp, rtt, err := t.exchange(ctx, conn, framed)
		// Retry once if the connection timed out or was closed by the
		// server while idle.
		if err != nil && attempt == 0 && ctx.Err() == nil && conn.dead() {
			continue
		}
		return resp, rtt, err
	}
}

// exchange sends one framed query on a new stream of conn.
func (t *doqTransport) exchange(ctx context.Context, conn quicConn, framed []byte) ([]byte, time.Duration, error) {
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
