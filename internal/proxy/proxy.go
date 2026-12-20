// Package proxy is fdpi's core: a local HTTP proxy that gets around
// SNI/Host-based blocking by splitting the first packet of each connection.
package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// Settings are the knobs that can change while the proxy runs.
type Settings struct {
	Mode  Mode
	Delay time.Duration
	// Sites gives some sites their own mode, overriding Mode. Treat it as
	// read-only: replace the whole map to change it.
	Sites map[string]Mode
}

// Proxy is an HTTP proxy (CONNECT and plain HTTP) that fragments the first
// packet sent to each server.
type Proxy struct {
	// Verbose logs every connection, including site names. Off by default:
	// a log of visited sites on disk could put the user at risk.
	Verbose bool

	mu       sync.RWMutex
	settings Settings
	resolver Resolver

	Stats Stats
}

func New(s Settings, r Resolver) *Proxy {
	return &Proxy{settings: s, resolver: r}
}

func (p *Proxy) Settings() Settings {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.settings
}

func (p *Proxy) SetSettings(s Settings) {
	p.mu.Lock()
	p.settings = s
	p.mu.Unlock()
}

func (p *Proxy) SetResolver(r Resolver) {
	p.mu.Lock()
	p.resolver = r
	p.mu.Unlock()
}

func (p *Proxy) currentResolver() Resolver {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.resolver
}

func (p *Proxy) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go p.handle(c)
	}
}

func (p *Proxy) logf(format string, args ...any) {
	if p.Verbose {
		log.Printf(format, args...)
	}
}

func (p *Proxy) handle(c net.Conn) {
	defer c.Close()
	defer func() {
		// One bad connection must never take the whole proxy down.
		if r := recover(); r != nil {
			log.Printf("recovered from panic: %v", r)
		}
	}()
	c.SetReadDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method == http.MethodConnect {
		p.handleConnect(c, br, req)
	} else {
		p.handleHTTP(c, req)
	}
}

func (p *Proxy) handleConnect(c net.Conn, br *bufio.Reader, req *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	up, err := p.dial(ctx, req.Host)
	cancel()
	p.Stats.record(err)
	if err != nil {
		p.logf("CONNECT %s: %v", req.Host, err)
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer up.Close()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	s := p.Settings()
	first, isTLS, err := readTLSRecord(br)
	if len(first) > 0 {
		if isTLS {
			sni, werr := sendClientHello(up, first, s.ModeFor(hostOnly(req.Host)), s.Delay)
			p.logf("CONNECT %s sni=%q", req.Host, sni)
			if werr != nil {
				return
			}
		} else if _, werr := up.Write(first); werr != nil {
			return
		}
	}
	if err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	pipe(c, br, up)
}

func (p *Proxy) handleHTTP(c net.Conn, req *http.Request) {
	if req.URL.Host == "" {
		io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\nthis is a proxy\n")
		return
	}
	hostport := req.URL.Host
	if _, _, err := net.SplitHostPort(hostport); err != nil {
		hostport = net.JoinHostPort(hostport, "80")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	up, err := p.dial(ctx, hostport)
	cancel()
	p.Stats.record(err)
	if err != nil {
		p.logf("HTTP %s: %v", hostport, err)
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer up.Close()
	p.logf("HTTP %s %s", req.Method, req.URL)

	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authorization")
	req.Close = true // one request per connection keeps this simple
	w := io.Writer(up)
	if s := p.Settings(); s.ModeFor(hostOnly(hostport)) != ModeNone {
		w = &hostSplitWriter{c: up, delay: s.Delay}
	}
	if err := req.Write(w); err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	pipe(c, nil, up)
}

// hostSplitWriter cuts the first write in the middle of the Host header
// value, so the header never appears whole in one TCP segment.
type hostSplitWriter struct {
	c     net.Conn
	delay time.Duration
	done  bool
}

func (w *hostSplitWriter) Write(b []byte) (int, error) {
	if w.done {
		return w.c.Write(b)
	}
	w.done = true
	i := bytes.Index(b, []byte("\r\nHost: "))
	if i < 0 {
		return w.c.Write(b)
	}
	start := i + len("\r\nHost: ")
	end := start + bytes.Index(b[start:], []byte("\r\n"))
	if end < start {
		end = start
	}
	cut := start + (end-start)/2
	if err := writeSegments(w.c, b, []int{start, cut}, w.delay); err != nil {
		return 0, err
	}
	return len(b), nil
}

// pipe copies in both directions until either side finishes.
func pipe(client net.Conn, clientBuf *bufio.Reader, up net.Conn) {
	var from io.Reader = client
	if clientBuf != nil {
		from = clientBuf // may hold bytes already read from client
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		io.Copy(up, from)
		closeWrite(up)
	}()
	go func() {
		defer wg.Done()
		io.Copy(client, up)
		closeWrite(client)
	}()
	wg.Wait()
}

func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		tc.CloseWrite()
	} else {
		c.Close()
	}
}
