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

	"golang.org/x/net/dns/dnsmessage"
)

// Resolver turns hostnames into IP addresses.
type Resolver interface {
	Lookup(ctx context.Context, host string) ([]net.IP, error)
}

type SystemResolver struct{}

func (SystemResolver) Lookup(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// DoHResolver resolves names over DNS-over-HTTPS (RFC 8484), so the network
// can't read or fake DNS answers. Use an IP-address URL (like
// https://1.1.1.1/dns-query) so reaching the resolver needs no DNS itself.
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

	// Ask for IPv4 and IPv6 at the same time.
	type result struct {
		ips []net.IP
		ttl uint32
		err error
	}
	ch4, ch6 := make(chan result, 1), make(chan result, 1)
	go func() { ips, ttl, err := r.query(ctx, host, dnsmessage.TypeA); ch4 <- result{ips, ttl, err} }()
	go func() { ips, ttl, err := r.query(ctx, host, dnsmessage.TypeAAAA); ch6 <- result{ips, ttl, err} }()
	a, aaaa := <-ch4, <-ch6

	ips := append(a.ips, aaaa.ips...)
	if len(ips) == 0 {
		if err := errors.Join(a.err, aaaa.err); err != nil {
			return nil, err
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

func (r *DoHResolver) query(ctx context.Context, host string, qtype dnsmessage.Type) ([]net.IP, uint32, error) {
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
		return nil, 0, fmt.Errorf("DNS server returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, 0, err
	}
	return parseAnswer(body, id, qtype)
}

func buildQuery(host string, qtype dnsmessage.Type) ([]byte, uint16, error) {
	name, err := dnsmessage.NewName(strings.TrimSuffix(host, ".") + ".")
	if err != nil {
		return nil, 0, fmt.Errorf("bad hostname %q: %w", host, err)
	}
	var idb [2]byte
	rand.Read(idb[:])
	id := binary.BigEndian.Uint16(idb[:])
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, 0, err
	}
	if err := b.Question(dnsmessage.Question{Name: name, Type: qtype, Class: dnsmessage.ClassINET}); err != nil {
		return nil, 0, err
	}
	msg, err := b.Finish()
	return msg, id, err
}

// parseAnswer returns the addresses of type qtype in a DNS response, and the
// shortest TTL among them.
func parseAnswer(m []byte, id uint16, qtype dnsmessage.Type) ([]net.IP, uint32, error) {
	var p dnsmessage.Parser
	h, err := p.Start(m)
	if err != nil {
		return nil, 0, err
	}
	if h.ID != id || !h.Response {
		return nil, 0, errors.New("unexpected DNS response")
	}
	if h.RCode != dnsmessage.RCodeSuccess && h.RCode != dnsmessage.RCodeNameError {
		return nil, 0, fmt.Errorf("DNS error: %v", h.RCode)
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil, 0, err
	}
	var ips []net.IP
	var ttl uint32
	for {
		ah, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		var ip net.IP
		switch {
		case ah.Type == qtype && qtype == dnsmessage.TypeA:
			r, err := p.AResource()
			if err != nil {
				return nil, 0, err
			}
			ip = net.IP(r.A[:])
		case ah.Type == qtype && qtype == dnsmessage.TypeAAAA:
			r, err := p.AAAAResource()
			if err != nil {
				return nil, 0, err
			}
			ip = net.IP(r.AAAA[:])
		default: // e.g. a CNAME on the way to the address
			if err := p.SkipAnswer(); err != nil {
				return nil, 0, err
			}
			continue
		}
		ips = append(ips, ip)
		if ttl == 0 || ah.TTL < ttl {
			ttl = ah.TTL
		}
	}
	return ips, ttl, nil
}

// isLocalHost reports whether h names this machine, so the DoH resolver
// leaves it to the system.
func isLocalHost(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	return h == "localhost" || strings.HasSuffix(h, ".localhost")
}
