package bench

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/transport"
)

// aliveAttempts is how many different domains are tried before a resolver
// is declared dead. Each is retried once on timeout.
const aliveAttempts = 3

// rebindTargets are the private addresses used for the rebinding test:
// loopback and the three RFC 1918 ranges, plus IPv6 loopback and ULA.
var rebindTargets = []netip.Addr{
	netip.MustParseAddr("127.0.0.1"),
	netip.MustParseAddr("10.0.0.1"),
	netip.MustParseAddr("172.16.0.1"),
	netip.MustParseAddr("192.168.0.1"),
	netip.MustParseAddr("::1"),
	netip.MustParseAddr("fd00::1"),
}

// rebindControl is a public address used to check that the rebinding test
// zone works through the resolver at all.
var rebindControl = netip.MustParseAddr("1.2.3.4")

// characterize connects to resolver i and works out its Status.
func (b *bench) characterize(ctx context.Context, i int) Status {
	b.mu.Lock()
	res := b.res.Results[i].Resolver
	b.mu.Unlock()

	if res.NeedsBootstrap() {
		ip, err := b.bootstrap(ctx, res.Host)
		if err != nil {
			return Status{State: StateError, Detail: "cannot look up " + res.Host + ": " + describeErr(err)}
		}
		res.Resolved = ip
		b.mu.Lock()
		b.res.Results[i].Resolver.Resolved = ip
		b.mu.Unlock()
	}
	tr, err := transport.New(res, b.cfg.Transport)
	if err != nil {
		return Status{State: StateError, Detail: err.Error()}
	}
	b.transports[i] = tr
	cctx, cancel := context.WithTimeout(ctx, max(4*b.cfg.Timeout, 5*time.Second))
	_, err = tr.Connect(cctx)
	cancel()
	if err != nil {
		_ = tr.Close()
		b.transports[i] = nil
		return Status{State: StateError, Detail: describeErr(err)}
	}

	st := b.checkAlive(ctx, i)
	if st.State != StateOK {
		_ = tr.Close()
		return st
	}
	st.Redirects = b.checkRedirects(ctx, i)
	st.Rebinding = b.checkRebinding(ctx, i)
	if b.cfg.DNSSEC {
		st.DNSSEC = b.checkDNSSEC(ctx, i)
	}
	return st
}

func (b *bench) checkAlive(ctx context.Context, i int) Status {
	var refused, noRecursion, invalid int
	var lastErr error
	for k := range aliveAttempts {
		name := b.cfg.Domains[k%len(b.cfg.Domains)]
		resp, err := b.ask(ctx, i, name, dnswire.TypeA, false)
		switch {
		case ctx.Err() != nil:
			return Status{State: StatePending}
		case errors.Is(err, errInvalidReply), errors.Is(err, transport.ErrMismatch):
			invalid++
		case err != nil:
			lastErr = err
		case resp.RCode == dnswire.RCodeSuccess && (len(resp.Answers) > 0 || resp.RecursionAvailable):
			return Status{State: StateOK}
		case resp.RCode == dnswire.RCodeRefused:
			refused++
		case resp.RCode == dnswire.RCodeSuccess:
			noRecursion++
		default:
			invalid++
		}
	}
	switch {
	case refused > 0:
		return Status{State: StateRefused}
	case noRecursion > 0:
		return Status{State: StateNoRecursion}
	case invalid > 0:
		return Status{State: StateInvalid}
	}
	st := Status{State: StateDead}
	if lastErr != nil && !errors.Is(lastErr, context.DeadlineExceeded) {
		st.Detail = describeErr(lastErr)
	}
	return st
}

// checkRedirects looks up three kinds of nonexistent name. A resolver that
// answers them with an address is hijacking NXDOMAIN responses.
func (b *bench) checkRedirects(ctx context.Context, i int) Redirects {
	r := Redirects{Tested: true}
	probes := []struct {
		name string
		flag *bool
	}{
		{randomLabel(12) + "." + randomTLD(), &r.BadDomains},
		{randomLabel(12) + ".com", &r.DotCom},
		{"www." + randomLabel(12) + ".com", &r.WWW},
	}
	replies := 0
	for _, p := range probes {
		resp, err := b.ask(ctx, i, p.name, dnswire.TypeA, false)
		if err != nil {
			continue
		}
		replies++
		if ips := resp.IPs(); resp.RCode == dnswire.RCodeSuccess && len(ips) > 0 {
			*p.flag = true
			r.To = ips[0]
		}
	}
	r.NeverAnswers = replies == 0 && ctx.Err() == nil
	return r
}

// checkRebinding asks for public names that resolve to private addresses.
// A protected resolver refuses to return them.
func (b *bench) checkRebinding(ctx context.Context, i int) Rebinding {
	r := Rebinding{Tested: true}
	resp, err := b.ask(ctx, i, rebindName(rebindControl, b.cfg.RebindZone), dnswire.TypeA, false)
	if err != nil || !slices.Contains(resp.IPs(), rebindControl) {
		r.Unknown = true
		return r
	}
	for _, target := range rebindTargets {
		qtype := dnswire.TypeA
		if target.Is6() {
			qtype = dnswire.TypeAAAA
		}
		resp, err := b.ask(ctx, i, rebindName(target, b.cfg.RebindZone), qtype, false)
		if ctx.Err() != nil {
			r.Unknown = true
			return r
		}
		// A resolver that withholds the address, by any means, protects
		// the client.
		leaked := err == nil && slices.Contains(resp.IPs(), target)
		r.Results = append(r.Results, RebindResult{Target: target, Blocked: !leaked})
	}
	return r
}

// rebindName encodes ip as an sslip.io-style name: 10-0-0-1.zone, fd00--1.zone.
func rebindName(ip netip.Addr, zone string) string {
	s := ip.String()
	if ip.Is4() {
		s = strings.ReplaceAll(s, ".", "-")
	} else {
		s = strings.ReplaceAll(s, ":", "-")
	}
	return s + "." + zone
}

// checkDNSSEC tests validation. A validating resolver may need to fetch a
// whole chain of keys before it can reject a broken signature, so these
// lookups get a longer timeout than timed queries, and no reply at all
// counts as inconclusive rather than as "does not validate".
func (b *bench) checkDNSSEC(ctx context.Context, i int) *DNSSEC {
	timeout := max(3*b.cfg.Timeout, 5*time.Second)
	d := &DNSSEC{}
	if resp, err := b.askWithin(ctx, i, b.cfg.DNSSECBogus, dnswire.TypeA, true, timeout); err == nil {
		d.RejectsBogus = resp.RCode == dnswire.RCodeServerFailure
	} else {
		d.Unknown = ctx.Err() == nil
	}
	if resp, err := b.askWithin(ctx, i, b.cfg.DNSSECSigned, dnswire.TypeA, true, timeout); err == nil {
		d.SetsAD = resp.AuthenticData
	}
	return d
}

type bootEntry struct {
	ready chan struct{}
	ip    netip.Addr
	err   error
}

// bootstrap resolves host once per run, preferring IPv4.
func (b *bench) bootstrap(ctx context.Context, host string) (netip.Addr, error) {
	b.bootMu.Lock()
	if e, ok := b.boot[host]; ok {
		b.bootMu.Unlock()
		<-e.ready
		return e.ip, e.err
	}
	e := &bootEntry{ready: make(chan struct{})}
	b.boot[host] = e
	b.bootMu.Unlock()
	defer close(e.ready)

	bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := b.cfg.Bootstrap(bctx, host)
	if err != nil {
		e.err = err
		return netip.Addr{}, err
	}
	for _, a := range addrs {
		if a.Unmap().Is4() {
			e.ip = a.Unmap()
			return e.ip, nil
		}
	}
	if len(addrs) == 0 {
		e.err = fmt.Errorf("no addresses for %s", host)
		return netip.Addr{}, e.err
	}
	e.ip = addrs[0]
	return e.ip, nil
}

// describeErr shortens common connection errors for display.
func describeErr(err error) string {
	var certErr *x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.As(err, &certErr):
		return "TLS certificate is not trusted"
	case errors.As(err, &hostErr):
		return "TLS certificate does not match the server name"
	case errors.As(err, &invalidErr):
		return "TLS certificate is invalid: " + invalidErr.Error()
	}
	if s, ok := describeNetErr(err); ok {
		return s
	}
	return err.Error()
}
