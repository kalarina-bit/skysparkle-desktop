package main

import (
	"encoding/binary"
	"errors"
	"strings"
)

// Minimal DNS wire-format helpers: enough to read the question, walk the answers
// (TTL, blocked addresses) and build blocked/servfail replies.

const (
	typeA     = 1
	typeCNAME = 5
	typeSOA   = 6
	typePTR   = 12
	typeMX    = 15
	typeTXT   = 16
	typeAAAA  = 28
	typeSRV   = 33
	typeOPT   = 41
	typeSVCB  = 64
	typeHTTPS = 65

	rcodeNoError  = 0
	rcodeServFail = 2
	rcodeNXDomain = 3
	rcodeRefused  = 5
)

var errShort = errors.New("dns: message too short")

type question struct {
	Name  string // lower case, without the trailing dot
	Type  uint16
	Class uint16
	End   int // offset right after the question
}

func typeName(t uint16) string {
	switch t {
	case typeA:
		return "A"
	case typeAAAA:
		return "AAAA"
	case typeCNAME:
		return "CNAME"
	case typeHTTPS:
		return "HTTPS"
	case typeSVCB:
		return "SVCB"
	case typeMX:
		return "MX"
	case typeTXT:
		return "TXT"
	case typePTR:
		return "PTR"
	case typeSRV:
		return "SRV"
	case typeSOA:
		return "SOA"
	}
	return "TYPE" + itoa(int(t))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// readName decodes a (possibly compressed) name starting at off.
// Returns the name and the offset after it in the original position.
func readName(msg []byte, off int) (string, int, error) {
	var sb strings.Builder
	end := -1
	jumps := 0
	for {
		if off >= len(msg) {
			return "", 0, errShort
		}
		l := int(msg[off])
		switch {
		case l == 0:
			if end < 0 {
				end = off + 1
			}
			return strings.ToLower(sb.String()), end, nil
		case l&0xC0 == 0xC0:
			if off+1 >= len(msg) {
				return "", 0, errShort
			}
			if end < 0 {
				end = off + 2
			}
			jumps++
			if jumps > 20 {
				return "", 0, errors.New("dns: compression loop")
			}
			off = int(binary.BigEndian.Uint16(msg[off:]) & 0x3FFF)
		case l&0xC0 != 0:
			return "", 0, errors.New("dns: bad label")
		default:
			if off+1+l > len(msg) {
				return "", 0, errShort
			}
			if sb.Len() > 0 {
				sb.WriteByte('.')
			}
			sb.Write(msg[off+1 : off+1+l])
			off += 1 + l
			if sb.Len() > 255 {
				return "", 0, errors.New("dns: name too long")
			}
		}
	}
}

func skipName(msg []byte, off int) (int, error) {
	for {
		if off >= len(msg) {
			return 0, errShort
		}
		l := int(msg[off])
		switch {
		case l == 0:
			return off + 1, nil
		case l&0xC0 == 0xC0:
			return off + 2, nil
		default:
			off += 1 + l
		}
	}
}

func parseQuestion(msg []byte) (question, error) {
	if len(msg) < 12 {
		return question{}, errShort
	}
	if binary.BigEndian.Uint16(msg[4:]) < 1 {
		return question{}, errors.New("dns: no question")
	}
	name, off, err := readName(msg, 12)
	if err != nil {
		return question{}, err
	}
	if off+4 > len(msg) {
		return question{}, errShort
	}
	return question{
		Name:  name,
		Type:  binary.BigEndian.Uint16(msg[off:]),
		Class: binary.BigEndian.Uint16(msg[off+2:]),
		End:   off + 4,
	}, nil
}

type answerInfo struct {
	RCode    int
	MinTTL   uint32 // smallest TTL in answer/authority; 0 if none
	HasTTL   bool
	Answers  int
	ZeroAddr bool // an A 0.0.0.0 or AAAA :: answer (typical server-side block)
}

// inspect walks the answer and authority sections of a response.
func inspect(msg []byte) (answerInfo, error) {
	var info answerInfo
	if len(msg) < 12 {
		return info, errShort
	}
	info.RCode = int(msg[3] & 0x0F)
	qd := int(binary.BigEndian.Uint16(msg[4:]))
	an := int(binary.BigEndian.Uint16(msg[6:]))
	ns := int(binary.BigEndian.Uint16(msg[8:]))
	info.Answers = an
	off := 12
	var err error
	for i := 0; i < qd; i++ {
		if off, err = skipName(msg, off); err != nil {
			return info, err
		}
		off += 4
	}
	for i := 0; i < an+ns; i++ {
		if off, err = skipName(msg, off); err != nil {
			return info, err
		}
		if off+10 > len(msg) {
			return info, errShort
		}
		t := binary.BigEndian.Uint16(msg[off:])
		ttl := binary.BigEndian.Uint32(msg[off+4:])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8:]))
		rd := off + 10
		if rd+rdlen > len(msg) {
			return info, errShort
		}
		if t != typeOPT {
			if t == typeSOA && i >= an && rdlen >= 4 {
				// negative caching: min(SOA TTL, SOA MINIMUM)
				if m := binary.BigEndian.Uint32(msg[rd+rdlen-4:]); m < ttl {
					ttl = m
				}
			}
			if !info.HasTTL || ttl < info.MinTTL {
				info.MinTTL = ttl
				info.HasTTL = true
			}
		}
		if i < an {
			if t == typeA && rdlen == 4 && allZero(msg[rd:rd+4]) {
				info.ZeroAddr = true
			}
			if t == typeAAAA && rdlen == 16 && allZero(msg[rd:rd+16]) {
				info.ZeroAddr = true
			}
		}
		off = rd + rdlen
	}
	return info, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// hasEDNS reports whether the query carries an OPT record and the UDP size it allows.
func ednsSize(msg []byte, q question) int {
	if len(msg) < 12 || binary.BigEndian.Uint16(msg[10:]) == 0 {
		return 512
	}
	off := q.End
	an := int(binary.BigEndian.Uint16(msg[6:])) + int(binary.BigEndian.Uint16(msg[8:]))
	ar := int(binary.BigEndian.Uint16(msg[10:]))
	var err error
	for i := 0; i < an+ar; i++ {
		if off, err = skipName(msg, off); err != nil || off+10 > len(msg) {
			return 512
		}
		t := binary.BigEndian.Uint16(msg[off:])
		if t == typeOPT {
			size := int(binary.BigEndian.Uint16(msg[off+2:]))
			if size < 512 {
				size = 512
			}
			if size > 4096 {
				size = 4096
			}
			return size
		}
		off += 10 + int(binary.BigEndian.Uint16(msg[off+8:]))
	}
	return 512
}

// replyHeader copies ID, opcode and RD from the query and sets QR+RA with the given rcode.
// The reply contains only the question.
func replyHeader(query []byte, q question, rcode int) []byte {
	out := make([]byte, q.End, q.End+32)
	copy(out, query[:q.End])
	out[2] = 0x80 | (query[2] & 0x79) // QR, keep opcode and RD
	out[3] = 0x80 | byte(rcode&0x0F)  // RA
	binary.BigEndian.PutUint16(out[4:], 1)
	binary.BigEndian.PutUint16(out[6:], 0)
	binary.BigEndian.PutUint16(out[8:], 0)
	binary.BigEndian.PutUint16(out[10:], 0)
	return out
}

// blockedReply answers A with 0.0.0.0, AAAA with :: and everything else with an empty NOERROR.
func blockedReply(query []byte, q question) []byte {
	out := replyHeader(query, q, rcodeNoError)
	var rdata []byte
	switch q.Type {
	case typeA:
		rdata = make([]byte, 4)
	case typeAAAA:
		rdata = make([]byte, 16)
	default:
		return out
	}
	binary.BigEndian.PutUint16(out[6:], 1)
	rr := make([]byte, 12, 12+len(rdata))
	rr[0], rr[1] = 0xC0, 0x0C // pointer to the question name
	binary.BigEndian.PutUint16(rr[2:], q.Type)
	binary.BigEndian.PutUint16(rr[4:], 1)
	binary.BigEndian.PutUint32(rr[6:], 300)
	binary.BigEndian.PutUint16(rr[10:], uint16(len(rdata)))
	rr = append(rr, rdata...)
	return append(out, rr...)
}

// truncated returns a reply with the TC bit and no records, telling the client to retry over TCP.
func truncated(resp []byte, q question) []byte {
	if len(resp) < q.End {
		return resp
	}
	out := make([]byte, q.End)
	copy(out, resp[:q.End])
	out[2] |= 0x02
	binary.BigEndian.PutUint16(out[4:], 1)
	binary.BigEndian.PutUint16(out[6:], 0)
	binary.BigEndian.PutUint16(out[8:], 0)
	binary.BigEndian.PutUint16(out[10:], 0)
	return out
}

// buildQuery makes a simple recursive query (used for the bootstrap lookup).
func buildQuery(id uint16, name string, qtype uint16) []byte {
	msg := make([]byte, 12, 64)
	binary.BigEndian.PutUint16(msg[0:], id)
	msg[2] = 0x01 // RD
	binary.BigEndian.PutUint16(msg[4:], 1)
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		msg = append(msg, byte(len(label)))
		msg = append(msg, label...)
	}
	msg = append(msg, 0, byte(qtype>>8), byte(qtype), 0, 1)
	return msg
}

// addresses returns A/AAAA addresses from the answer section.
func addresses(msg []byte) ([][]byte, uint32) {
	var out [][]byte
	var ttl uint32 = 300
	if len(msg) < 12 {
		return nil, 0
	}
	qd := int(binary.BigEndian.Uint16(msg[4:]))
	an := int(binary.BigEndian.Uint16(msg[6:]))
	off := 12
	var err error
	for i := 0; i < qd; i++ {
		if off, err = skipName(msg, off); err != nil {
			return nil, 0
		}
		off += 4
	}
	for i := 0; i < an; i++ {
		if off, err = skipName(msg, off); err != nil || off+10 > len(msg) {
			return out, ttl
		}
		t := binary.BigEndian.Uint16(msg[off:])
		rttl := binary.BigEndian.Uint32(msg[off+4:])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8:]))
		rd := off + 10
		if rd+rdlen > len(msg) {
			return out, ttl
		}
		if (t == typeA && rdlen == 4) || (t == typeAAAA && rdlen == 16) {
			out = append(out, append([]byte(nil), msg[rd:rd+rdlen]...))
			if rttl < ttl {
				ttl = rttl
			}
		}
		off = rd + rdlen
	}
	return out, ttl
}
