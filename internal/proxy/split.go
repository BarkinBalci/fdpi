package proxy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// Mode selects how the first bytes of a connection are disguised.
type Mode int

const (
	ModeNone   Mode = iota
	ModeTLSRec      // split the ClientHello into two TLS records
	ModeTCP         // send the ClientHello in several TCP segments
	ModeBoth        // both of the above
)

var modeNames = map[Mode]string{
	ModeNone:   "none",
	ModeTLSRec: "tlsrec",
	ModeTCP:    "tcp",
	ModeBoth:   "both",
}

// Modes lists every mode, in the order the site tester tries them.
var Modes = []Mode{ModeNone, ModeTLSRec, ModeTCP, ModeBoth}

func (m Mode) String() string {
	if s, ok := modeNames[m]; ok {
		return s
	}
	return fmt.Sprintf("Mode(%d)", int(m))
}

// ParseMode turns "none", "tlsrec", "tcp" or "both" into a Mode.
func ParseMode(s string) (Mode, error) {
	for m, name := range modeNames {
		if name == s {
			return m, nil
		}
	}
	return 0, fmt.Errorf("unknown mode %q (want tlsrec, tcp, both or none)", s)
}

// splitConn disguises the first write on a connection when it is a whole
// TLS ClientHello record. The site tester wraps its own TLS connections
// in it, so tests go through exactly the same splitting code as the proxy.
type splitConn struct {
	net.Conn
	mode  Mode
	delay time.Duration
	done  bool
}

func (c *splitConn) Write(b []byte) (int, error) {
	if c.done {
		return c.Conn.Write(b)
	}
	c.done = true
	rec, isTLS, err := readTLSRecord(bytes.NewReader(b))
	if err != nil || !isTLS || len(rec) != len(b) {
		return c.Conn.Write(b)
	}
	if _, err := sendClientHello(c.Conn, rec, c.mode, c.delay); err != nil {
		return 0, err
	}
	return len(b), nil
}

const (
	recordHeaderLen      = 5
	recordTypeHandshake  = 0x16
	handshakeClientHello = 0x01
	extServerName        = 0x0000
)

// readTLSRecord reads one complete TLS record. If the data does not start
// like a TLS handshake record, it returns whatever bytes it read with
// isTLS=false, so the caller can forward them unchanged.
func readTLSRecord(r io.Reader) (rec []byte, isTLS bool, err error) {
	hdr := make([]byte, recordHeaderLen)
	n, err := io.ReadFull(r, hdr)
	if err != nil {
		return hdr[:n], false, err
	}
	if hdr[0] != recordTypeHandshake || hdr[1] != 0x03 {
		return hdr, false, nil
	}
	length := int(binary.BigEndian.Uint16(hdr[3:5]))
	rec = make([]byte, recordHeaderLen+length)
	copy(rec, hdr)
	if _, err := io.ReadFull(r, rec[recordHeaderLen:]); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// findSNI locates the server name inside a TLS ClientHello record.
// It returns the hostname's offset within rec and its length.
func findSNI(rec []byte) (off, length int, err error) {
	errShort := errors.New("truncated ClientHello")
	p := recordHeaderLen
	need := func(n int) bool { return p+n <= len(rec) }

	if !need(4) || rec[p] != handshakeClientHello {
		return 0, 0, errors.New("not a ClientHello")
	}
	p += 4      // handshake type + 24-bit length
	p += 2 + 32 // client_version + random
	if !need(1) {
		return 0, 0, errShort
	}
	p += 1 + int(rec[p]) // session_id
	if !need(2) {
		return 0, 0, errShort
	}
	p += 2 + int(binary.BigEndian.Uint16(rec[p:])) // cipher_suites
	if !need(1) {
		return 0, 0, errShort
	}
	p += 1 + int(rec[p]) // compression_methods
	if !need(2) {
		return 0, 0, errShort
	}
	extEnd := p + 2 + int(binary.BigEndian.Uint16(rec[p:]))
	p += 2
	if extEnd > len(rec) {
		return 0, 0, errShort
	}
	for p+4 <= extEnd {
		typ := binary.BigEndian.Uint16(rec[p:])
		l := int(binary.BigEndian.Uint16(rec[p+2:]))
		p += 4
		if p+l > extEnd {
			return 0, 0, errShort
		}
		if typ == extServerName {
			// server_name_list length(2), name_type(1), host_name length(2), host_name
			if l < 5 || rec[p+2] != 0 {
				return 0, 0, errors.New("malformed SNI")
			}
			nl := int(binary.BigEndian.Uint16(rec[p+3:]))
			if 5+nl > l {
				return 0, 0, errShort
			}
			return p + 5, nl, nil
		}
		p += l
	}
	return 0, 0, errors.New("no SNI")
}

// splitRecord turns one TLS record into two, cutting the payload at cut
// (an offset into rec, which must lie inside the payload). The server
// reassembles them; a DPI box that only reads the first record does not
// see the whole hostname.
func splitRecord(rec []byte, cut int) []byte {
	payload := rec[recordHeaderLen:]
	k := cut - recordHeaderLen
	out := make([]byte, 0, len(rec)+recordHeaderLen)
	out = appendRecord(out, rec[:3], payload[:k])
	out = appendRecord(out, rec[:3], payload[k:])
	return out
}

func appendRecord(dst, typeAndVersion, payload []byte) []byte {
	dst = append(dst, typeAndVersion...)
	dst = binary.BigEndian.AppendUint16(dst, uint16(len(payload)))
	return append(dst, payload...)
}

// writeSegments writes data in pieces cut at the given offsets, pausing
// between them so each piece leaves the machine as its own TCP segment.
func writeSegments(c net.Conn, data []byte, cuts []int, delay time.Duration) error {
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	}
	prev := 0
	for _, cut := range cuts {
		if cut <= prev || cut >= len(data) {
			continue
		}
		if _, err := c.Write(data[prev:cut]); err != nil {
			return err
		}
		prev = cut
		time.Sleep(delay)
	}
	_, err := c.Write(data[prev:])
	return err
}

// sendClientHello forwards a ClientHello record to the server, disguised
// according to mode. It returns the SNI it found, if any, for logging.
func sendClientHello(c net.Conn, rec []byte, mode Mode, delay time.Duration) (string, error) {
	off, n, err := findSNI(rec)
	if err != nil {
		// No hostname to hide: still split early so the record is not whole.
		off, n = recordHeaderLen+1, 0
	}
	sni := string(rec[off : off+n])
	mid := off + n/2 // cut through the middle of the hostname

	switch mode {
	case ModeNone:
		_, err = c.Write(rec)
	case ModeTLSRec:
		_, err = c.Write(splitRecord(rec, mid))
	case ModeTCP:
		err = writeSegments(c, rec, []int{1, mid}, delay)
	case ModeBoth:
		out := splitRecord(rec, mid)
		// First record ends at mid; the second record's header follows it.
		// Also cut the first record inside the hostname's first half.
		err = writeSegments(c, out, []int{1, off + n/4, mid}, delay)
	}
	return sni, err
}
