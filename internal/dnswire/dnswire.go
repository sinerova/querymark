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
	"strings"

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
//
// A query is always one question and at most one OPT record, so Pack
// writes the wire format directly; the output is the same as
// dnsmessage.Builder's, byte for byte.
func (q Query) Pack(buf []byte) ([]byte, error) {
	flags := uint16(1 << 8) // RD
	if q.CD {
		flags |= 1 << 4
	}
	var arcount byte
	if q.UDPSize > 0 {
		arcount = 1
	}
	b := binary.BigEndian.AppendUint16(buf[:0], q.ID)
	b = binary.BigEndian.AppendUint16(b, flags)
	b = append(b, 0, 1, 0, 0, 0, 0, 0, arcount) // QDCOUNT, ANCOUNT, NSCOUNT, ARCOUNT
	b, err := appendName(b, q.Name)
	if err != nil {
		return nil, err
	}
	b = binary.BigEndian.AppendUint16(b, uint16(q.Type))
	b = binary.BigEndian.AppendUint16(b, uint16(dnsmessage.ClassINET))
	if q.UDPSize == 0 {
		return b, nil
	}

	// The EDNS(0) OPT record (RFC 6891): the root name, the payload size in
	// place of a class, and the DO bit in the TTL.
	var ttl uint32
	if q.DO {
		ttl = 1 << 15
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(dnsmessage.TypeOPT))
	b = binary.BigEndian.AppendUint16(b, q.UDPSize)
	b = binary.BigEndian.AppendUint32(b, ttl)
	if !q.Pad {
		return binary.BigEndian.AppendUint16(b, 0), nil // RDLENGTH
	}
	// Pad the message, counting RDLENGTH and the option's own 4-byte
	// header, to a multiple of paddingBlock.
	pad := (paddingBlock - (len(b)+2+4)%paddingBlock) % paddingBlock
	b = binary.BigEndian.AppendUint16(b, uint16(4+pad)) // RDLENGTH
	b = binary.BigEndian.AppendUint16(b, optionCodePadding)
	b = binary.BigEndian.AppendUint16(b, uint16(pad))
	return append(b, zeroPad[:pad]...), nil
}

// Limits on names and labels in wire format (RFC 1035).
const (
	maxNameLen  = 255
	maxLabelLen = 63
)

// appendName appends name to b in uncompressed wire format. It accepts
// what dnsmessage does: "." is the root, a trailing dot is otherwise
// optional, and every label is 1 to 63 bytes long.
func appendName(b []byte, name string) ([]byte, error) {
	if name == "" {
		return nil, errors.New("dnswire: empty name")
	}
	rest := strings.TrimSuffix(name, ".")
	if rest == "" {
		return append(b, 0), nil
	}
	// The wire form adds a length byte in front and the root label's zero
	// byte at the end; the dots in between become length bytes.
	if len(rest)+2 > maxNameLen {
		return nil, fmt.Errorf("dnswire: invalid name %q: too long", name)
	}
	for {
		label, tail, more := strings.Cut(rest, ".")
		switch {
		case label == "":
			return nil, fmt.Errorf("dnswire: invalid name %q: empty label", name)
		case len(label) > maxLabelLen:
			return nil, fmt.Errorf("dnswire: invalid name %q: label longer than 63 bytes", name)
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
		if !more {
			return append(b, 0), nil
		}
		rest = tail
	}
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
	// A reply nearly always repeats the query's question uncompressed,
	// which equalQuestions confirms without parsing. Anything else, such as
	// a compressed name, a malformed one, or a different question, is left
	// to the parser.
	return equalQuestions(a, b) || sameParsedQuestion(a, b)
}

// equalQuestions reports whether a and b start with the same question,
// written without compression. It only reports a match that
// sameParsedQuestion would also report: false means "not sure", not
// "different".
func equalQuestions(a, b []byte) bool {
	if len(a) < HeaderLen || len(b) < HeaderLen ||
		binary.BigEndian.Uint16(a[4:]) == 0 || binary.BigEndian.Uint16(b[4:]) == 0 {
		return false
	}
	// The names have the same labels, so the two walks stay in step.
	i := HeaderLen
	for {
		if i >= len(a) || i >= len(b) || a[i] != b[i] {
			return false
		}
		n := int(a[i])
		i++
		if n == 0 {
			break
		}
		// Lengths above maxLabelLen mark pointers and reserved label types.
		if n > maxLabelLen || i+n > len(a) || i+n > len(b) {
			return false
		}
		for j := i; j < i+n; j++ {
			// The parser rejects labels that contain dots.
			if a[j] == '.' || !equalFoldASCII(a[j], b[j]) {
				return false
			}
		}
		i += n
	}
	return i-HeaderLen <= maxNameLen &&
		len(a) >= i+4 && len(b) >= i+4 && bytes.Equal(a[i:i+4], b[i:i+4]) // QTYPE, QCLASS
}

// equalFoldASCII reports whether x and y are equal, ignoring the case of
// ASCII letters.
func equalFoldASCII(x, y byte) bool {
	if x == y {
		return true
	}
	x |= 0x20
	return x == y|0x20 && 'a' <= x && x <= 'z'
}

// sameParsedQuestion is SameQuestion for any pair of messages.
func sameParsedQuestion(a, b []byte) bool {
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
