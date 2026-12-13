package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

const testSNI = "blocked.example.org"

// realClientHello captures the ClientHello Go's own TLS stack sends.
func realClientHello(t *testing.T) []byte {
	t.Helper()
	cli, srv := net.Pipe()
	go tls.Client(cli, &tls.Config{ServerName: testSNI}).Handshake()
	rec, isTLS, err := readTLSRecord(srv)
	srv.Close()
	if err != nil || !isTLS {
		t.Fatalf("readTLSRecord: tls=%v err=%v", isTLS, err)
	}
	return rec
}

func TestFindSNI(t *testing.T) {
	rec := realClientHello(t)
	off, n, err := findSNI(rec)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(rec[off : off+n]); got != testSNI {
		t.Fatalf("SNI = %q, want %q", got, testSNI)
	}
}

func TestSplitRecord(t *testing.T) {
	rec := realClientHello(t)
	off, n, _ := findSNI(rec)
	out := splitRecord(rec, off+n/2)

	var payload []byte
	r := bytes.NewReader(out)
	count := 0
	for r.Len() > 0 {
		part, isTLS, err := readTLSRecord(r)
		if err != nil || !isTLS {
			t.Fatalf("record %d: tls=%v err=%v", count, isTLS, err)
		}
		payload = append(payload, part[recordHeaderLen:]...)
		count++
	}
	if count != 2 {
		t.Fatalf("got %d records, want 2", count)
	}
	if !bytes.Equal(payload, rec[recordHeaderLen:]) {
		t.Fatal("reassembled payload differs from original")
	}
	if bytes.Contains(out, []byte(testSNI)) {
		t.Fatal("hostname still appears whole on the wire")
	}
}

func startProxy(t *testing.T, mode Mode) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := New(Settings{Mode: mode, Delay: time.Millisecond}, SystemResolver{})
	go p.Serve(ln)
	t.Cleanup(func() { ln.Close() })
	return "http://" + ln.Addr().String()
}

func clientVia(proxy string) *http.Client {
	pu, _ := url.Parse(proxy)
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(pu),
			TLSClientConfig: &tls.Config{
				ServerName:         testSNI,
				InsecureSkipVerify: true, // test server has a throwaway cert
			},
		},
	}
}

// End to end: a real HTTPS server must still accept the fragmented handshake.
func TestHTTPSThroughProxy(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello "+r.TLS.ServerName)
	}))
	defer srv.Close()

	for name, mode := range map[string]Mode{"none": ModeNone, "tlsrec": ModeTLSRec, "tcp": ModeTCP, "both": ModeBoth} {
		t.Run(name, func(t *testing.T) {
			resp, err := clientVia(startProxy(t, mode)).Get(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if string(body) != "hello "+testSNI {
				t.Fatalf("body = %q", body)
			}
		})
	}
}

// What a DPI box would see: in tlsrec/both modes the hostname must never be
// contiguous in the byte stream, and the first record must be cut short.
func TestWireDoesNotContainSNI(t *testing.T) {
	for name, mode := range map[string]Mode{"tlsrec": ModeTLSRec, "both": ModeBoth} {
		t.Run(name, func(t *testing.T) {
			ln, _ := net.Listen("tcp", "127.0.0.1:0")
			defer ln.Close()
			got := make(chan []byte, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
				b, _ := io.ReadAll(c)
				c.Close()
				got <- b
			}()

			proxy := startProxy(t, mode)
			pc, err := net.Dial("tcp", proxy[len("http://"):])
			if err != nil {
				t.Fatal(err)
			}
			defer pc.Close()
			io.WriteString(pc, "CONNECT "+ln.Addr().String()+" HTTP/1.1\r\nHost: x\r\n\r\n")
			resp, err := http.ReadResponse(bufio.NewReader(pc), nil)
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("CONNECT failed: %v", err)
			}
			pc.Write(realClientHello(t))

			wire := <-got
			if bytes.Contains(wire, []byte(testSNI)) {
				t.Fatal("hostname visible on the wire")
			}
			if len(wire) < 5 || wire[0] != 0x16 {
				t.Fatal("not a TLS record")
			}
			first := int(binary.BigEndian.Uint16(wire[3:5]))
			if first+recordHeaderLen >= len(wire) {
				t.Fatal("ClientHello was not split into records")
			}
		})
	}
}

func TestPlainHTTPThroughProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "plain "+r.Host)
	}))
	defer srv.Close()
	resp, err := clientVia(startProxy(t, ModeBoth)).Get(srv.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "plain "+srv.Listener.Addr().String() {
		t.Fatalf("body = %q", body)
	}
}

func TestParseDNSAnswer(t *testing.T) {
	q, id, err := buildQuery("example.com", 1)
	if err != nil {
		t.Fatal(err)
	}
	m := bytes.Clone(q)
	m[2], m[3] = 0x81, 0x80 // response, no error
	m[7] = 1                // one answer
	m = append(m, 0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0x0E, 0x10, 0, 4, 93, 184, 215, 14)
	ips, ttl, err := parseAnswer(m, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) != 1 || ips[0].String() != "93.184.215.14" || ttl != 3600 {
		t.Fatalf("got %v ttl %d", ips, ttl)
	}
}

type trackedConn struct {
	net.Conn
	closed chan struct{}
}

func (c *trackedConn) Close() error {
	close(c.closed)
	return c.Conn.Close()
}

// fakeDial: "dead" never answers, "refused" fails at once, "good" connects
// at once, "slow" connects after 400 ms.
func fakeDial(slowClosed chan struct{}) func(context.Context, string) (net.Conn, error) {
	return func(ctx context.Context, addr string) (net.Conn, error) {
		switch addr {
		case "dead":
			<-ctx.Done()
			return nil, ctx.Err()
		case "refused":
			return nil, errors.New("connection refused")
		case "slow":
			time.Sleep(400 * time.Millisecond)
			a, _ := net.Pipe()
			return &trackedConn{a, slowClosed}, nil
		}
		a, _ := net.Pipe()
		return a, nil
	}
}

func TestDialRaceSkipsDeadAddress(t *testing.T) {
	start := time.Now()
	c, err := dialRace(context.Background(), []string{"dead", "good"}, 50*time.Millisecond, fakeDial(nil))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("took %v; a dead first address should cost only the stagger", d)
	}
}

func TestDialRaceMovesOnImmediatelyAfterRefusal(t *testing.T) {
	start := time.Now()
	c, err := dialRace(context.Background(), []string{"refused", "good"}, time.Hour, fakeDial(nil))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("took %v; should not wait for the stagger after a refusal", d)
	}
}

func TestDialRaceClosesLosers(t *testing.T) {
	closed := make(chan struct{})
	c, err := dialRace(context.Background(), []string{"slow", "good"}, 50*time.Millisecond, fakeDial(closed))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.(*trackedConn); ok {
		t.Fatal("slow address should have lost the race")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("losing connection was never closed")
	}
}

func TestDialRaceAllFail(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := dialRace(ctx, []string{"refused", "dead"}, 10*time.Millisecond, fakeDial(nil))
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestInterleave(t *testing.T) {
	in := []net.IP{net.ParseIP("1.1.1.1"), net.ParseIP("1.0.0.1"), net.ParseIP("2606:4700::1111")}
	got := interleave(in)
	want := []string{"1.1.1.1", "2606:4700::1111", "1.0.0.1"}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
