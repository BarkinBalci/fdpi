package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// TestResult says whether a site could be reached with one mode.
type TestResult struct {
	Mode string `json:"mode"`
	OK   bool   `json:"ok"`
	Ms   int64  `json:"ms"`
	Err  string `json:"err,omitempty"`
}

// NormalizeHost turns user input such as "https://Example.com/page" into a
// bare hostname, or returns an error if it isn't one.
func NormalizeHost(in string) (string, error) {
	s := strings.TrimSpace(in)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", err
		}
		s = u.Hostname()
	} else {
		s, _, _ = strings.Cut(s, "/")
		if h, _, err := net.SplitHostPort(s); err == nil {
			s = h
		}
	}
	s = strings.TrimSuffix(strings.ToLower(s), ".")
	if s == "" || len(s) > 253 || net.ParseIP(s) != nil {
		return "", errors.New("enter a site name like example.com")
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return "", errors.New("enter a site name like example.com")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", errors.New("enter a site name like example.com")
			}
		}
	}
	return s, nil
}

// TestSite tries to open https://host/ once with every mode, in parallel,
// and reports which modes got through. It uses the same splitting code and
// resolver as the proxy, and checks the site's certificate, so a block
// page or a fake server counts as a failure.
func (p *Proxy) TestSite(ctx context.Context, host string) []TestResult {
	delay := p.Settings().Delay
	results := make([]TestResult, len(Modes))
	var wg sync.WaitGroup
	for i, m := range Modes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			err := p.tryMode(ctx, host, "443", m, delay, nil)
			results[i] = TestResult{Mode: m.String(), OK: err == nil, Ms: time.Since(start).Milliseconds()}
			if err != nil {
				results[i].Err = describe(err)
			}
		}()
	}
	wg.Wait()
	return results
}

func (p *Proxy) tryMode(ctx context.Context, host, port string, m Mode, delay time.Duration, tlsConf *tls.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := p.dial(ctx, net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	defer raw.Close()
	if dl, ok := ctx.Deadline(); ok {
		raw.SetDeadline(dl)
	}
	if tlsConf == nil {
		tlsConf = &tls.Config{}
	}
	tlsConf = tlsConf.Clone()
	tlsConf.ServerName = host
	tlsConf.NextProtos = []string{"http/1.1"}
	tc := tls.Client(&splitConn{Conn: raw, mode: m, delay: delay}, tlsConf)
	if err := tc.HandshakeContext(ctx); err != nil {
		return err
	}
	// The handshake can succeed and the connection still be cut right after,
	// so make one small request too.
	fmt.Fprintf(tc, "HEAD / HTTP/1.1\r\nHost: %s\r\nUser-Agent: fdpi-sitetest\r\nConnection: close\r\n\r\n", host)
	resp, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// describe turns network errors into short words a user can act on.
func describe(err error) string {
	s := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(s, "timeout"):
		return "timed out"
	case strings.Contains(s, "reset") || strings.Contains(s, "forcibly closed"):
		return "connection reset"
	case strings.Contains(s, "certificate"):
		return "wrong certificate (possible block page)"
	case strings.Contains(s, "resolve"):
		return "site name not found"
	case strings.Contains(s, "refused"):
		return "connection refused"
	case strings.Contains(s, "EOF"):
		return "connection closed"
	}
	return s
}
