package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNormalizeHost(t *testing.T) {
	good := map[string]string{
		"example.com":                   "example.com",
		"  Example.COM  ":               "example.com",
		"https://www.example.com/a?b=c": "www.example.com",
		"example.com/path":              "example.com",
		"example.com:443":               "example.com",
		"xn--bcher-kva.example.":        "xn--bcher-kva.example",
	}
	for in, want := range good {
		if got, err := NormalizeHost(in); err != nil || got != want {
			t.Errorf("NormalizeHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1.2.3.4", "exa mple.com", "a..b", "evil.com\r\nX: y", "<script>"} {
		if _, err := NormalizeHost(in); err == nil {
			t.Errorf("NormalizeHost(%q) accepted", in)
		}
	}
}

// recordingConn counts writes, to see that splitConn really splits.
type recordingConn struct {
	net.Conn
	writes int
}

func (c *recordingConn) Write(b []byte) (int, error) {
	c.writes++
	return c.Conn.Write(b)
}

func TestTryModeAgainstRealTLSServer(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p := New(Settings{Mode: ModeBoth, Delay: time.Millisecond}, SystemResolver{})
	conf := &tls.Config{InsecureSkipVerify: true} // throwaway test certificate
	for _, m := range Modes {
		if err := p.tryMode(context.Background(), host, port, m, time.Millisecond, conf); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
}

func TestTryModeReportsCertificateMismatch(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p := New(Settings{}, SystemResolver{})
	err := p.tryMode(context.Background(), host, port, ModeBoth, time.Millisecond, nil)
	if err == nil {
		t.Fatal("a server with a wrong certificate (like a block page) must count as failure")
	}
	if got := describe(err); got != "wrong certificate (possible block page)" {
		t.Errorf("describe = %q", got)
	}
}

func TestSplitConnSplitsClientHello(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	go func() { // drain
		buf := make([]byte, 4096)
		for {
			if _, err := b.Read(buf); err != nil {
				return
			}
		}
	}()
	rec := &recordingConn{Conn: a}
	sc := &splitConn{Conn: rec, mode: ModeTCP, delay: time.Millisecond}
	hello := realClientHello(t)
	if n, err := sc.Write(hello); err != nil || n != len(hello) {
		t.Fatal(n, err)
	}
	if rec.writes < 3 {
		t.Fatalf("ClientHello went out in %d writes, want it split", rec.writes)
	}
	before := rec.writes
	sc.Write([]byte("later data"))
	if rec.writes != before+1 {
		t.Fatal("only the first write should be split")
	}
}

func TestStatsNewestFirstAndBounded(t *testing.T) {
	var s Stats
	for i := range recentEvents + 10 {
		var err error
		if i%2 == 0 {
			err = errors.New("x")
		}
		s.record(string(rune('a'+i%26)), err)
	}
	total, failed, recent := s.Snapshot()
	if total != recentEvents+10 || failed != (recentEvents+10)/2 || len(recent) != recentEvents {
		t.Fatalf("total=%d failed=%d len=%d", total, failed, len(recent))
	}
	if !recent[0].Time.After(recent[len(recent)-1].Time) && recent[0].Time != recent[len(recent)-1].Time {
		t.Fatal("not newest first")
	}
	s.Clear()
	if _, _, r := s.Snapshot(); len(r) != 0 {
		t.Fatal("Clear left events")
	}
}
