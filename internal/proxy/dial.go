package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

func (p *Proxy) dial(ctx context.Context, hostport string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else if ips, err = p.currentResolver().Lookup(ctx, host); err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	addrs := make([]string, 0, len(ips))
	for _, ip := range interleave(ips) {
		addrs = append(addrs, net.JoinHostPort(ip.String(), port))
	}
	return dialRace(ctx, addrs, dialStagger, func(ctx context.Context, addr string) (net.Conn, error) {
		return d.DialContext(ctx, "tcp", addr)
	})
}

// dialStagger is how long one connection attempt gets a head start before
// the next address is tried in parallel (RFC 8305 suggests 250 ms).
const dialStagger = 250 * time.Millisecond

// dialRace connects to the first address that answers. It starts with
// addrs[0] and starts the next address whenever the current attempts fail
// or stagger passes without an answer, so a dead or blocked address costs
// at most a fraction of a second, not a full timeout. Connections that
// finish after the winner are closed.
func dialRace(ctx context.Context, addrs []string, stagger time.Duration,
	dial func(context.Context, string) (net.Conn, error)) (net.Conn, error) {
	if len(addrs) == 0 {
		return nil, errors.New("no addresses")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		c   net.Conn
		err error
	}
	results := make(chan result, len(addrs))
	next, pending := 0, 0
	start := func() {
		addr := addrs[next]
		next++
		pending++
		go func() {
			c, err := dial(ctx, addr)
			results <- result{c, err}
		}()
	}

	start()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	var firstErr error
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.err == nil {
				// Close any slower attempts that still connect.
				go func(n int) {
					for range n {
						if late := <-results; late.c != nil {
							late.c.Close()
						}
					}
				}(pending)
				return r.c, nil
			}
			if firstErr == nil {
				firstErr = r.err
			}
			if next < len(addrs) {
				start()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if next < len(addrs) {
				start()
				timer.Reset(stagger)
			}
		}
	}
	return nil, firstErr
}

// interleave orders addresses IPv4, IPv6, IPv4, ... so a network without
// working IPv6 (or without IPv4) still gets a good address early.
func interleave(ips []net.IP) []net.IP {
	var v4, v6 []net.IP
	for _, ip := range ips {
		if ip.To4() != nil {
			v4 = append(v4, ip)
		} else {
			v6 = append(v6, ip)
		}
	}
	out := make([]net.IP, 0, len(ips))
	for i := 0; i < len(v4) || i < len(v6); i++ {
		if i < len(v4) {
			out = append(out, v4[i])
		}
		if i < len(v6) {
			out = append(out, v6[i])
		}
	}
	return out
}
