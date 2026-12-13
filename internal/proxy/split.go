package proxy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"golang.org/x/crypto/cryptobyte"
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
	errMalformed := errors.New("malformed ClientHello")
	s := cryptobyte.String(rec[recordHeaderLen:])
	var msgType uint8
	var hello cryptobyte.String
	if !s.ReadUint8(&msgType) || msgType != handshakeClientHello || !s.ReadUint24LengthPrefixed(&hello) {
		return 0, 0, errors.New("not a whole ClientHello")
	}
	var sessionID, suites, compression, exts cryptobyte.String
	if !hello.Skip(2+32) || // version, random
		!hello.ReadUint8LengthPrefixed(&sessionID) ||
		!hello.ReadUint16LengthPrefixed(&suites) ||
		!hello.ReadUint8LengthPrefixed(&compression) ||
		!hello.ReadUint16LengthPrefixed(&exts) {
		return 0, 0, errMalformed
	}
	for !exts.Empty() {
		var typ uint16
		var data cryptobyte.String
		if !exts.ReadUint16(&typ) || !exts.ReadUint16LengthPrefixed(&data) {
			return 0, 0, errMalformed
		}
		if typ != extServerName {
			continue
		}
		var names cryptobyte.String
		if !data.ReadUint16LengthPrefixed(&names) {
			return 0, 0, errMalformed
		}
		for !names.Empty() {
			var nameType uint8
			var name cryptobyte.String
			if !names.ReadUint8(&nameType) || !names.ReadUint16LengthPrefixed(&name) {
				return 0, 0, errMalformed
			}
			if nameType == 0 { // host_name
				// name is a sub-slice of rec running to its end of capacity,
				// so the capacities give its offset.
				return cap(rec) - cap(name), len(name), nil
			}
		}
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
