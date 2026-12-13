// Package ui serves fdpi's control page: a small web app on 127.0.0.1 that
// the tray icon opens in an app-style window.
//
// Only fdpi's own window may use it. Every request must be addressed to the
// exact local address (stops DNS rebinding). The window is unlocked by a
// one-time link (the long-lived token never reaches browser history), and
// every change needs a custom header that other websites cannot send.
package ui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/BarkinBalci/fdpi/internal/icon"
	"github.com/BarkinBalci/fdpi/internal/proxy"
)

//go:embed static
var staticFiles embed.FS

// State is everything the page shows.
type State struct {
	Version   string        `json:"version"`
	Paused    bool          `json:"paused"`
	Mode      string        `json:"mode"`
	DelayMs   int           `json:"delayMs"`
	DoH       string        `json:"doh"`
	Autostart bool          `json:"autostart"`
	Installed bool          `json:"installed"`
	ProxyAddr string        `json:"proxyAddr"`
	StartedAt time.Time     `json:"startedAt"`
	Total     uint64        `json:"total"`
	Failed    uint64        `json:"failed"`
	Recent    []proxy.Event `json:"recent"`
}

// SettingsUpdate is what the settings form sends.
type SettingsUpdate struct {
	Mode    string `json:"mode"`
	DelayMs int    `json:"delayMs"`
	DoH     string `json:"doh"`
}

// Backend is the running app, as the page sees it.
type Backend interface {
	State() State
	SetPaused(bool) error
	ApplySettings(SettingsUpdate) error
	SetAutostart(bool) error
	TestSite(ctx context.Context, host string) []proxy.TestResult
	ClearRecent()
	OpenLog() error
	Quit()
	Uninstall() error
}

type Server struct {
	addr    string
	token   string
	session string // cookie value for unlocked windows; new every run
	b       Backend

	mu    sync.Mutex
	codes map[string]time.Time // one-time open-link codes and their expiry
}

func NewServer(addr, token string, b Backend) *Server {
	return &Server{addr: addr, token: token, session: randomHex(32), b: b, codes: map[string]time.Time{}}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

const (
	cookieName = "fdpi_session"
	codeTTL    = 60 * time.Second
)

// OpenURL returns a link that unlocks one fdpi window. It works once, for a
// minute.
func (s *Server) OpenURL() string {
	code := randomHex(16)
	s.mu.Lock()
	now := time.Now()
	for c, exp := range s.codes {
		if now.After(exp) {
			delete(s.codes, c)
		}
	}
	s.codes[code] = now.Add(codeTTL)
	s.mu.Unlock()
	return "http://" + s.addr + "/open?code=" + code
}

func (s *Server) useCode(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.codes[code]
	delete(s.codes, code)
	return ok && time.Now().Before(exp)
}

func (s *Server) Serve(ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (s *Server) Handler() http.Handler {
	static, _ := fs.Sub(staticFiles, "static")
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Write(icon.ICO(false))
	})
	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(icon.PNG(64, false))
	})
	mux.HandleFunc("GET /open", s.handleOpen)
	mux.HandleFunc("GET /{$}", s.handleIndex)

	mux.HandleFunc("GET /api/state", s.api(func(r *http.Request) (any, error) { return s.b.State(), nil }))
	mux.HandleFunc("POST /api/pause", s.api(func(r *http.Request) (any, error) {
		var in struct {
			Paused bool `json:"paused"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return nil, s.b.SetPaused(in.Paused)
	}))
	mux.HandleFunc("POST /api/settings", s.api(func(r *http.Request) (any, error) {
		var in SettingsUpdate
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return nil, s.b.ApplySettings(in)
	}))
	mux.HandleFunc("POST /api/autostart", s.api(func(r *http.Request) (any, error) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return nil, s.b.SetAutostart(in.Enabled)
	}))
	mux.HandleFunc("POST /api/test", s.api(func(r *http.Request) (any, error) {
		var in struct {
			Host string `json:"host"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		host, err := proxy.NormalizeHost(in.Host)
		if err != nil {
			return nil, err
		}
		return map[string]any{"host": host, "results": s.b.TestSite(r.Context(), host)}, nil
	}))
	mux.HandleFunc("POST /api/recent/clear", s.api(func(r *http.Request) (any, error) { s.b.ClearRecent(); return nil, nil }))
	mux.HandleFunc("POST /api/log/open", s.api(func(r *http.Request) (any, error) { return nil, s.b.OpenLog() }))
	mux.HandleFunc("POST /api/quit", s.api(func(r *http.Request) (any, error) {
		go func() { time.Sleep(200 * time.Millisecond); s.b.Quit() }() // let the reply go out first
		return nil, nil
	}))
	mux.HandleFunc("POST /api/uninstall", s.api(func(r *http.Request) (any, error) { return nil, s.b.Uninstall() }))
	mux.HandleFunc("POST /api/open-url", s.api(func(r *http.Request) (any, error) {
		if !s.bearerOK(r) { // only other fdpi processes (they know the token), never the page
			return nil, errForbidden
		}
		return map[string]string{"url": s.OpenURL()}, nil
	}))
	return s.guard(mux)
}

var errForbidden = errors.New("forbidden")

// guard applies the checks every request must pass, and safe headers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.addr {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !s.useCode(r.URL.Query().Get("code")) {
		s.serveFile(w, "locked.html")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: s.session, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if !s.cookieOK(r) {
		s.serveFile(w, "locked.html")
		return
	}
	s.serveFile(w, "index.html")
}

func (s *Server) serveFile(w http.ResponseWriter, name string) {
	b, err := staticFiles.ReadFile("static/" + name)
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(b)
}

func (s *Server) cookieOK(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.session)) == 1
}

func (s *Server) bearerOK(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// api wraps a JSON endpoint with authentication.
func (s *Server) api(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authed := s.bearerOK(r)
		if !authed && s.cookieOK(r) {
			// Cookie from an unlocked window: the request must come from the page itself.
			// Browsers won't let other sites add this header without our
			// permission, and we never grant it.
			authed = r.Header.Get("X-Fdpi") == "1"
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+s.addr {
				authed = false
			}
		}
		if !authed {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		out, err := fn(r)
		switch {
		case errors.Is(err, errForbidden):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		case err != nil:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case out == nil:
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		default:
			writeJSON(w, http.StatusOK, out)
		}
	}
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// ---- client side: used by other fdpi processes --------------------------------

func call(addr, token, path string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	c := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("fdpi answered %s", resp.Status)
	}
	return resp, nil
}

// RequestQuit asks the running fdpi to quit cleanly.
func RequestQuit(addr, token string) error {
	resp, err := call(addr, token, "/api/quit")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// RequestOpenURL asks the running fdpi for a one-time link that opens a new window.
func RequestOpenURL(addr, token string) (string, error) {
	resp, err := call(addr, token, "/api/open-url")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if !strings.HasPrefix(out.URL, "http://"+addr+"/") {
		return "", errors.New("unexpected link from fdpi")
	}
	return out.URL, nil
}
