package proxy

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestMatchSite(t *testing.T) {
	rules := map[string]Mode{"example.com": ModeTCP, "deep.www.example.com": ModeNone}
	cases := map[string]string{
		"example.com":              "example.com",
		"WWW.Example.com.":         "example.com",
		"a.b.example.com":          "example.com",
		"deep.www.example.com":     "deep.www.example.com",
		"x.deep.www.example.com":   "deep.www.example.com",
		"notexample.com":           "",
		"example.com.evil.example": "",
		"com":                      "",
		"1.2.3.4":                  "",
	}
	for host, want := range cases {
		if got, _, _ := MatchSite(rules, host); got != want {
			t.Errorf("MatchSite(%q) = %q, want %q", host, got, want)
		}
	}
}

type fixedResolver struct{ ip net.IP }

func (r fixedResolver) Lookup(context.Context, string) ([]net.IP, error) {
	return []net.IP{r.ip}, nil
}

// wireFor sends a ClientHello through a proxy with settings s to a server
// reached by testSNI, and returns what the server received.
func wireFor(t *testing.T, s Settings) []byte {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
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

	pln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pln.Close()
	go New(s, fixedResolver{net.IPv4(127, 0, 0, 1)}).Serve(pln)

	pc, err := net.Dial("tcp", pln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	io.WriteString(pc, "CONNECT "+testSNI+":"+port+" HTTP/1.1\r\nHost: x\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(pc), nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT failed: %v", err)
	}
	pc.Write(realClientHello(t))
	return <-got
}

// A site rule replaces the default mode for that site only.
func TestSiteRuleOverridesMode(t *testing.T) {
	hello := realClientHello(t)
	split := Settings{Mode: ModeTLSRec, Delay: time.Millisecond}
	if wire := wireFor(t, split); bytes.Contains(wire, []byte(testSNI)) {
		t.Fatal("default mode should split the hostname")
	}

	split.Sites = map[string]Mode{"example.org": ModeNone}
	if wire := wireFor(t, split); len(wire) != len(hello) || !bytes.Contains(wire, []byte(testSNI)) {
		t.Fatal("a none rule for the parent domain should send the ClientHello unchanged")
	}

	whole := Settings{Mode: ModeNone, Sites: map[string]Mode{testSNI: ModeTLSRec}}
	if wire := wireFor(t, whole); bytes.Contains(wire, []byte(testSNI)) {
		t.Fatal("a tlsrec rule should split the hostname even when the default is none")
	}
}
