// Package dnswire builds DNS queries and parses DNS responses.
//
// It is a thin layer over golang.org/x/net/dns/dnsmessage so that the rest
// of Querymark never depends on a particular DNS codec. Swapping the codec
// later only touches this package.
package dnswire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"

	"golang.org/x/net/dns/dnsmessage"
)

// Type is a DNS resource record type.
type Type = dnsmessage.Type

// RCode is a DNS response code.
type RCode = dnsmessage.RCode

// Record types and response codes used by Querymark.
const (
	TypeA     = dnsmessage.TypeA
	TypeAAAA  = dnsmessage.TypeAAAA
	TypeCNAME = dnsmessage.TypeCNAME
	TypeNS    = dnsmessage.TypeNS

	RCodeSuccess        = dnsmessage.RCodeSuccess
	RCodeFormatError    = dnsmessage.RCodeFormatError
	RCodeServerFailure  = dnsmessage.RCodeServerFailure
	RCodeNameError      = dnsmessage.RCodeNameError
	RCodeNotImplemented = dnsmessage.RCodeNotImplemented
	RCodeRefused        = dnsmessage.RCodeRefused
)

// HeaderLen is the size of a DNS message header.
const HeaderLen = 12

// paddingBlock is the block size recommended by RFC 8467 for padding queries
// sent over encrypted transports.
const paddingBlock = 128

const optionCodePadding = 12 // RFC 7830

// zeroPad backs EDNS(0) padding options without per-query heap allocations.
var zeroPad [paddingBlock]byte

// ErrShortMessage is returned for messages too short to hold a header.
var ErrShortMessage = errors.New("dnswire: message too short")

// Query describes a single-question DNS query.
type Query struct {
	ID   uint16
	Name string // domain name; a trailing dot is optional
	Type Type

	// UDPSize is the EDNS(0) payload size to advertise. Zero sends no OPT record.
	UDPSize uint16
	// DO sets the EDNS(0) "DNSSEC OK" bit. It requires UDPSize > 0.
	DO bool
	// CD sets the "checking disabled" header bit.
	CD bool
	// Pad adds EDNS(0) padding to a multiple of 128 bytes (RFC 8467). It is
	// meant for encrypted transports and requires UDPSize > 0.
	Pad bool
}

// Pack encodes q, appending to buf[:0]. It does not allocate when buf has
// room for the message.
func (q Query) Pack(buf []byte) ([]byte, error) {
	name, err := newName(q.Name)
	if err != nil {
		return nil, err
	}
	pad := -1
	if q.Pad && q.UDPSize > 0 {
		// Uncompressed wire length of a single-question query with OPT + padding:
		// 12-byte header + wire name + 4-byte qtype/qclass + 11-byte OPT header + 4-byte option header.
		wireNameLen := int(name.Length) + 1
		if name.Length == 1 && name.Data[0] == '.' {
			wireNameLen = 1
		}
		total := HeaderLen + wireNameLen + 4 + 11 + 4
		pad = (paddingBlock - total%paddingBlock) % paddingBlock
	}
	return q.pack(buf, name, pad)
}

func (q Query) pack(buf []byte, name dnsmessage.Name, pad int) ([]byte, error) {
	b := dnsmessage.NewBuilder(buf[:0], dnsmessage.Header{
		ID:               q.ID,
		RecursionDesired: true,
		CheckingDisabled: q.CD,
	})
	// No compression: a query holds a single name, so there is nothing to
	// compress, and the compression map would cost an allocation.
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	if err := b.Question(dnsmessage.Question{Name: name, Type: q.Type, Class: dnsmessage.ClassINET}); err != nil {
		return nil, err
	}
	if q.UDPSize > 0 {
		if err := b.StartAdditionals(); err != nil {
			return nil, err
		}
		var rh dnsmessage.ResourceHeader
		if err := rh.SetEDNS0(int(q.UDPSize), dnsmessage.RCodeSuccess, q.DO); err != nil {
			return nil, err
		}
		var opt dnsmessage.OPTResource
		if pad >= 0 {
			opt.Options = []dnsmessage.Option{{Code: optionCodePadding, Data: zeroPad[:pad]}}
		}
		if err := b.OPTResource(rh, opt); err != nil {
			return nil, err
		}
	}
	return b.Finish()
}

// newName returns s as a fully qualified name. It builds the name in place
// rather than appending a dot to s, so it does not allocate.
func newName(s string) (dnsmessage.Name, error) {
	var n dnsmessage.Name
	if s == "" {
		return n, errors.New("dnswire: empty name")
	}
	fqdn := s[len(s)-1] == '.'
	size := len(s)
	if !fqdn {
		size++
	}
	if size > len(n.Data) {
		if !fqdn {
			s += "."
		}
		_, err := dnsmessage.NewName(s) // fails: the name is too long
		return n, fmt.Errorf("dnswire: invalid name %q: %w", s, err)
	}
	copy(n.Data[:], s)
	n.Data[size-1] = '.'
	n.Length = uint8(size)
	return n, nil
}

// ID returns the message ID of msg, or 0 if msg is too short.
func ID(msg []byte) uint16 {
	if len(msg) < 2 {
		return 0
	}
	return binary.BigEndian.Uint16(msg)
}

// SetID overwrites the message ID of msg in place.
func SetID(msg []byte, id uint16) {
	if len(msg) >= 2 {
		binary.BigEndian.PutUint16(msg, id)
	}
}

// Answer is one parsed answer record.
type Answer struct {
	Name   string
	Type   Type
	TTL    uint32
	IP     netip.Addr // A and AAAA records
	Target string     // CNAME records
}

// Response is a parsed DNS response.
type Response struct {
	ID                 uint16
	RCode              RCode
	Response           bool
	Authoritative      bool
	Truncated          bool
	RecursionAvailable bool
	AuthenticData      bool

	// QName and QType come from the first question, if any.
	QName string
	QType Type

	Answers []Answer
}

// Parse decodes a DNS response. Answer records other than A, AAAA and CNAME
// are skipped.
func Parse(msg []byte) (*Response, error) {
	r := new(Response)
	if err := parse(msg, r, true); err != nil {
		return nil, err
	}
	return r, nil
}

// CheckRCode validates msg exactly as Parse does and returns its response
// code. Unlike Parse it does not allocate, so it suits callers that only
// need to know how a query went.
func CheckRCode(msg []byte) (RCode, error) {
	var r Response
	if err := parse(msg, &r, false); err != nil {
		return 0, err
	}
	return r.RCode, nil
}

// parse validates msg and fills in r's header fields. If full is set, it
// also records the question and the A, AAAA and CNAME answers. Validation
// does not depend on full, so Parse and CheckRCode always agree.
func parse(msg []byte, r *Response, full bool) error {
	if len(msg) < HeaderLen {
		return ErrShortMessage
	}
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil {
		return err
	}
	r.ID = h.ID
	r.RCode = h.RCode
	r.Response = h.Response
	r.Authoritative = h.Authoritative
	r.Truncated = h.Truncated
	r.RecursionAvailable = h.RecursionAvailable
	r.AuthenticData = h.AuthenticData

	q, err := p.Question()
	switch {
	case err == nil:
		if full {
			r.QName = q.Name.String()
			r.QType = q.Type
		}
		if err := p.SkipAllQuestions(); err != nil {
			return err
		}
	case errors.Is(err, dnsmessage.ErrSectionDone):
		// Some servers send error responses with no question.
	default:
		return err
	}
	// A truncated response may legitimately end before its answers.
	if r.Truncated {
		return nil
	}
	for {
		ah, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			return nil
		}
		if err != nil {
			return err
		}
		a := Answer{Type: ah.Type, TTL: ah.TTL}
		switch ah.Type {
		case dnsmessage.TypeA:
			rr, err := p.AResource()
			if err != nil {
				return err
			}
			a.IP = netip.AddrFrom4(rr.A)
		case dnsmessage.TypeAAAA:
			rr, err := p.AAAAResource()
			if err != nil {
				return err
			}
			a.IP = netip.AddrFrom16(rr.AAAA)
		case dnsmessage.TypeCNAME:
			rr, err := p.CNAMEResource()
			if err != nil {
				return err
			}
			if full {
				a.Target = rr.CNAME.String()
			}
		default:
			if err := p.SkipAnswer(); err != nil {
				return err
			}
			continue
		}
		if full {
			a.Name = ah.Name.String()
			r.Answers = append(r.Answers, a)
		}
	}
}

// IPs returns the addresses from all A and AAAA answers.
func (r *Response) IPs() []netip.Addr {
	var ips []netip.Addr
	for _, a := range r.Answers {
		if a.IP.IsValid() {
			ips = append(ips, a.IP)
		}
	}
	return ips
}

// SameQuestion reports whether two messages carry the same first question
// (name compared case-insensitively, type and class equal). Transports use
// it to make sure a response belongs to the query it is matched with.
func SameQuestion(a, b []byte) bool {
	qa, ok := firstQuestion(a)
	if !ok {
		return false
	}
	qb, ok := firstQuestion(b)
	if !ok {
		return false
	}
	return qa.Type == qb.Type && qa.Class == qb.Class &&
		bytes.EqualFold(qa.Name.Data[:qa.Name.Length], qb.Name.Data[:qb.Name.Length])
}

func firstQuestion(msg []byte) (dnsmessage.Question, bool) {
	var p dnsmessage.Parser
	if _, err := p.Start(msg); err != nil {
		return dnsmessage.Question{}, false
	}
	q, err := p.Question()
	return q, err == nil
}

// ReplyOptions controls how Reply builds a response. It exists for tests
// and fake servers.
type ReplyOptions struct {
	RCode         RCode
	IPs           []netip.Addr
	TTL           uint32
	NoRecursion   bool // clear the RA bit
	AuthenticData bool
	Truncated     bool
}

// Reply builds a response to query. A records are added for IPv4 addresses
// in opts.IPs when the question type is A, and AAAA records for IPv6
// addresses when it is AAAA.
func Reply(query []byte, opts ReplyOptions) ([]byte, error) {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil {
		return nil, err
	}
	q, err := p.Question()
	if err != nil {
		return nil, err
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 h.ID,
		Response:           true,
		RecursionDesired:   h.RecursionDesired,
		RecursionAvailable: !opts.NoRecursion,
		AuthenticData:      opts.AuthenticData,
		Truncated:          opts.Truncated,
		RCode:              opts.RCode,
	})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	if err := b.Question(q); err != nil {
		return nil, err
	}
	if err := b.StartAnswers(); err != nil {
		return nil, err
	}
	for _, ip := range opts.IPs {
		rh := dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: opts.TTL}
		switch {
		case ip.Is4() && q.Type == dnsmessage.TypeA:
			rh.Type = dnsmessage.TypeA
			err = b.AResource(rh, dnsmessage.AResource{A: ip.As4()})
		case ip.Is6() && !ip.Is4In6() && q.Type == dnsmessage.TypeAAAA:
			rh.Type = dnsmessage.TypeAAAA
			err = b.AAAAResource(rh, dnsmessage.AAAAResource{AAAA: ip.As16()})
		}
		if err != nil {
			return nil, err
		}
	}
	return b.Finish()
}

// QuestionName returns the first question's name (with trailing dot) and
// type from a query, for use by fake servers.
func QuestionName(msg []byte) (string, Type, bool) {
	q, ok := firstQuestion(msg)
	if !ok {
		return "", 0, false
	}
	return q.Name.String(), q.Type, true
}
