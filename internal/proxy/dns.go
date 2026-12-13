package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Resolver turns hostnames into IP addresses.
type Resolver interface {
	Lookup(ctx context.Context, host string) ([]net.IP, error)
}

type SystemResolver struct{}

func (SystemResolver) Lookup(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// DoHResolver resolves names over DNS-over-HTTPS (RFC 8484, wire format),
// so the ISP cannot read or tamper with DNS answers. Use an IP-address URL
// (like https://1.1.1.1/dns-query) so resolving the resolver needs no DNS
// and no SNI is sent.
type DoHResolver struct {
	URL    string
	client *http.Client

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	ips     []net.IP
	expires time.Time
}

func NewDoHResolver(url string) *DoHResolver {
	tr := &http.Transport{
		Proxy:             nil, // never send DNS through ourselves
		ForceAttemptHTTP2: true,
		IdleConnTimeout:   90 * time.Second,
	}
	return &DoHResolver{
		URL:    url,
		client: &http.Client{Transport: tr, Timeout: 10 * time.Second},
		cache:  map[string]cacheEntry{},
	}
}

func (r *DoHResolver) Lookup(ctx context.Context, host string) ([]net.IP, error) {
	if isLocalHost(host) {
		return SystemResolver{}.Lookup(ctx, host)
	}
	key := strings.ToLower(host)
	r.mu.Lock()
	if e, ok := r.cache[key]; ok && time.Now().Before(e.expires) {
		r.mu.Unlock()
		return e.ips, nil
	}
	r.mu.Unlock()

	// Ask for A and AAAA in parallel; prefer IPv4 first (more often routable).
	type result struct {
		ips []net.IP
		ttl uint32
		err error
	}
	ch4, ch6 := make(chan result, 1), make(chan result, 1)
	go func() { ips, ttl, err := r.query(ctx, host, 1); ch4 <- result{ips, ttl, err} }()
	go func() { ips, ttl, err := r.query(ctx, host, 28); ch6 <- result{ips, ttl, err} }()
	a, aaaa := <-ch4, <-ch6

	ips := append(a.ips, aaaa.ips...)
	if len(ips) == 0 {
		if a.err != nil {
			return nil, a.err
		}
		if aaaa.err != nil {
			return nil, aaaa.err
		}
		return nil, fmt.Errorf("no addresses for %s", host)
	}
	ttl := a.ttl
	if ttl == 0 || (aaaa.ttl != 0 && aaaa.ttl < ttl) {
		ttl = aaaa.ttl
	}
	ttl = max(30, min(ttl, 3600))
	r.mu.Lock()
	r.cache[key] = cacheEntry{ips, time.Now().Add(time.Duration(ttl) * time.Second)}
	r.mu.Unlock()
	return ips, nil
}

func (r *DoHResolver) query(ctx context.Context, host string, qtype uint16) ([]net.IP, uint32, error) {
	msg, id, err := buildQuery(host, qtype)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(msg))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("DoH server returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, 0, err
	}
	return parseAnswer(body, id, qtype)
}

func buildQuery(host string, qtype uint16) ([]byte, uint16, error) {
	var idb [2]byte
	rand.Read(idb[:])
	id := binary.BigEndian.Uint16(idb[:])
	b := binary.BigEndian.AppendUint16(nil, id)
	b = append(b, 0x01, 0x00)             // flags: recursion desired
	b = append(b, 0, 1, 0, 0, 0, 0, 0, 0) // 1 question
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 {
			return nil, 0, fmt.Errorf("bad hostname %q", host)
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, qtype)
	b = binary.BigEndian.AppendUint16(b, 1) // class IN
	return b, id, nil
}

// skipName advances past a (possibly compressed) DNS name.
func skipName(m []byte, p int) (int, error) {
	for {
		if p >= len(m) {
			return 0, errors.New("truncated name")
		}
		l := int(m[p])
		switch {
		case l == 0:
			return p + 1, nil
		case l&0xC0 == 0xC0:
			return p + 2, nil // pointer ends the name
		default:
			p += 1 + l
		}
	}
}

func parseAnswer(m []byte, id, qtype uint16) ([]net.IP, uint32, error) {
	if len(m) < 12 {
		return nil, 0, errors.New("short DNS response")
	}
	if binary.BigEndian.Uint16(m) != id {
		return nil, 0, errors.New("DNS id mismatch")
	}
	if rcode := m[3] & 0x0F; rcode != 0 && rcode != 3 { // 3 = NXDOMAIN
		return nil, 0, fmt.Errorf("DNS error rcode %d", rcode)
	}
	qd := int(binary.BigEndian.Uint16(m[4:]))
	an := int(binary.BigEndian.Uint16(m[6:]))
	p := 12
	var err error
	for range qd {
		if p, err = skipName(m, p); err != nil {
			return nil, 0, err
		}
		p += 4
	}
	var ips []net.IP
	var ttl uint32
	for range an {
		if p, err = skipName(m, p); err != nil {
			return nil, 0, err
		}
		if p+10 > len(m) {
			return nil, 0, errors.New("truncated answer")
		}
		typ := binary.BigEndian.Uint16(m[p:])
		t := binary.BigEndian.Uint32(m[p+4:])
		rdlen := int(binary.BigEndian.Uint16(m[p+8:]))
		p += 10
		if p+rdlen > len(m) {
			return nil, 0, errors.New("truncated rdata")
		}
		if typ == qtype && (rdlen == 4 || rdlen == 16) {
			ips = append(ips, net.IP(bytes.Clone(m[p:p+rdlen])))
			if ttl == 0 || t < ttl {
				ttl = t
			}
		}
		p += rdlen
	}
	return ips, ttl, nil
}

// isLocalHost reports whether h names this machine, so the DoH resolver
// leaves it to the system.
func isLocalHost(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	return h == "localhost" || strings.HasSuffix(h, ".localhost")
}
