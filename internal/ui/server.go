// Package ui serves fdpi's control page: a small web app on 127.0.0.1 that
// the tray icon opens in an app-style window. Pages are templ components;
// htmx swaps in the parts that change.
//
// Only fdpi's own window may use it:
//   - every request must be addressed to the exact local address, which
//     defeats DNS rebinding;
//   - a window is unlocked by a one-time link, so the long-lived token never
//     reaches browser history;
//   - changes must be same-origin (Go's CrossOriginProtection) and carry
//     htmx's HX-Request header, which other sites can't send.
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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/BarkinBalci/fdpi/internal/icon"
	"github.com/BarkinBalci/fdpi/internal/proxy"
	"github.com/BarkinBalci/fdpi/internal/ui/views"
)

//go:embed static
var staticFiles embed.FS

// State is what the running app reports to the page.
type State struct {
	Version      string
	Paused       bool
	Mode         string
	Sites        map[string]string // site exceptions: hostname → mode; read-only
	DelayMs      int
	DoH          string
	Autostart    bool
	UpdateChecks bool
	Installed    bool
	Total        uint64
	Update       string // a newer version, if one is out
}

// SettingsUpdate is what the settings form sends.
type SettingsUpdate struct {
	Mode         string
	DelayMs      int
	DoH          string
	UpdateChecks bool
}

// Backend is the running app, as the page sees it.
type Backend interface {
	State() State
	SetPaused(bool) error
	ApplySettings(SettingsUpdate) error
	// SetSiteMode gives host its own mode; an empty mode removes it.
	SetSiteMode(host, mode string) error
	SetAutostart(bool) error
	TestSite(ctx context.Context, host string) []proxy.TestResult
	OpenLog() error
	OpenUpdate() error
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
	last  views.Results        // the latest site test, re-shown after "Use"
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
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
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
		w.Write(icon.ICO())
	})
	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(icon.PNG(icon.Tray(64, false)))
	})
	mux.HandleFunc("GET /open", s.handleOpen)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if !s.cookieOK(r) {
			render(w, r, views.Locked())
			return
		}
		render(w, r, views.Index(s.page()))
	})

	mux.HandleFunc("GET /status", s.part(func(r *http.Request) (templ.Component, error) {
		return views.StatusCard(s.status()), nil
	}))
	mux.HandleFunc("POST /pause", s.part(func(r *http.Request) (templ.Component, error) {
		if err := s.b.SetPaused(r.FormValue("paused") == "true"); err != nil {
			return nil, err
		}
		return views.StatusCard(s.status()), nil
	}))
	mux.HandleFunc("POST /settings", s.part(s.handleSettings))
	mux.HandleFunc("POST /test", s.part(s.handleTest))
	mux.HandleFunc("POST /mode", s.part(s.handleUseMode))
	mux.HandleFunc("POST /site", s.part(s.handleSite))
	mux.HandleFunc("POST /update", s.part(func(r *http.Request) (templ.Component, error) {
		return templ.NopComponent, s.b.OpenUpdate()
	}))
	mux.HandleFunc("POST /log", s.part(func(r *http.Request) (templ.Component, error) {
		return templ.NopComponent, s.b.OpenLog()
	}))
	mux.HandleFunc("POST /quit", s.part(func(r *http.Request) (templ.Component, error) {
		go func() { time.Sleep(200 * time.Millisecond); s.b.Quit() }() // let the reply go out first
		return views.Message("fdpi has stopped."), nil
	}))
	mux.HandleFunc("POST /uninstall", s.part(func(r *http.Request) (templ.Component, error) {
		if err := s.b.Uninstall(); err != nil {
			return nil, err
		}
		return views.Message("Uninstalling fdpi…"), nil
	}))

	// For other fdpi processes, which know the token.
	mux.HandleFunc("POST /api/open-url", s.bearer(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"url": s.OpenURL()})
	}))
	mux.HandleFunc("POST /api/quit", s.bearer(func(w http.ResponseWriter, r *http.Request) {
		go func() { time.Sleep(200 * time.Millisecond); s.b.Quit() }()
		writeJSON(w, map[string]bool{"ok": true})
	}))

	return s.guard(http.NewCrossOriginProtection().Handler(mux))
}

// contentSecurityPolicy allows only fdpi's own files: no inline scripts or
// styles, no eval, no frames, and connections only back to fdpi.
const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; " +
	"img-src 'self'; connect-src 'self'; form-action 'self'; " +
	"frame-src 'none'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'"

// guard applies the checks every request must pass, and safe headers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.addr {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !s.useCode(r.URL.Query().Get("code")) {
		render(w, r, views.Locked())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: s.session, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) cookieOK(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.session)) == 1
}

func (s *Server) bearerOK(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// part serves a piece of the page to an unlocked window. Changes must also
// come from htmx, which sends HX-Request; other sites can't add it.
func (s *Server) part(fn func(*http.Request) (templ.Component, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.cookieOK(r) || (r.Method != http.MethodGet && r.Header.Get("HX-Request") != "true") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		c, err := fn(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		render(w, r, c)
	}
}

func (s *Server) bearer(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.bearerOK(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		fn(w, r)
	}
}

func render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		http.Error(w, "render failed", http.StatusInternalServerError)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// ---- view models -----------------------------------------------------------

func (s *Server) page() views.Page {
	st := s.b.State()
	return views.Page{Version: st.Version, Status: statusView(st), Settings: settingsView(st), Sites: sitesView(st)}
}

func sitesView(st State) views.Sites {
	v := views.Sites{}
	for host, mode := range st.Sites {
		v.Rules = append(v.Rules, views.SiteRule{Host: host, Mode: mode})
	}
	slices.SortFunc(v.Rules, func(a, b views.SiteRule) int { return strings.Compare(a.Host, b.Host) })
	return v
}

// effectiveMode is the mode host gets, and the exception that gives it, if
// any.
func effectiveMode(st State, host string) (mode, rule string) {
	if key, m, ok := proxy.MatchSite(st.Sites, host); ok {
		return m, key
	}
	return st.Mode, ""
}

func (s *Server) status() views.Status { return statusView(s.b.State()) }

func statusView(st State) views.Status {
	return views.Status{Paused: st.Paused, Total: st.Total, Update: st.Update}
}

func settingsView(st State) views.Settings {
	return views.Settings{Mode: st.Mode, DelayMs: st.DelayMs, DoH: st.DoH, Autostart: st.Autostart,
		UpdateChecks: st.UpdateChecks, Installed: st.Installed}
}

// handleSettings saves the settings form whenever a field changes, and
// shows the form again (with what went wrong, if anything).
func (s *Server) handleSettings(r *http.Request) (templ.Component, error) {
	st := s.b.State()
	doh := r.FormValue("dns")
	if doh == "custom" {
		doh = strings.TrimSpace(r.FormValue("dnsCustom"))
		if doh == "" {
			doh = st.DoH // "Custom" just picked: wait for an address
		}
	}
	delay, err := strconv.Atoi(r.FormValue("delayMs"))
	if err != nil {
		delay = -1 // rejected by validation below, with a clear message
	}
	err = s.b.ApplySettings(SettingsUpdate{Mode: r.FormValue("mode"), DelayMs: delay, DoH: doh,
		UpdateChecks: r.FormValue("updates") == "on"})
	if err == nil && st.Installed {
		if want := r.FormValue("autostart") == "on"; want != st.Autostart {
			err = s.b.SetAutostart(want)
		}
	}
	v := settingsView(s.b.State())
	if err != nil {
		v.Err = err.Error()
	}
	// "Custom" picked but no address typed yet: keep it selected.
	v.PickCustom = r.FormValue("dns") == "custom" && views.IsPreset(v.DoH)
	return views.SettingsForm(v), nil
}

func (s *Server) handleTest(r *http.Request) (templ.Component, error) {
	host, err := proxy.NormalizeHost(r.FormValue("host"))
	if err != nil {
		return views.ResultsView(views.Results{Err: err.Error()}), nil
	}
	res := views.Results{Host: host}
	res.Current, res.Rule = effectiveMode(s.b.State(), host)
	for _, t := range s.b.TestSite(r.Context(), host) {
		res.Rows = append(res.Rows, views.Row{Mode: t.Mode, OK: t.OK, Ms: t.Ms, Err: t.Err})
	}
	s.mu.Lock()
	s.last = res
	s.mu.Unlock()
	return views.ResultsView(res), nil
}

// handleUseMode switches to a mode from the test results, and refreshes
// both the results and the settings form.
func (s *Server) handleUseMode(r *http.Request) (templ.Component, error) {
	st := s.b.State()
	if err := s.b.ApplySettings(SettingsUpdate{Mode: r.FormValue("mode"), DelayMs: st.DelayMs, DoH: st.DoH, UpdateChecks: st.UpdateChecks}); err != nil {
		return nil, err
	}
	st = s.b.State()
	res := s.refreshLast(st)
	settings := settingsView(st)
	settings.OOB = true
	return templ.Join(views.ResultsView(res), views.SettingsForm(settings)), nil
}

// refreshLast updates the latest site test's method in use, after the
// settings changed, and returns it.
func (s *Server) refreshLast(st State) views.Results {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last.Host != "" {
		s.last.Current, s.last.Rule = effectiveMode(st, s.last.Host)
	}
	return s.last
}

// handleSite adds, changes or removes a site exception, from the
// exceptions card or the test results, and refreshes both.
func (s *Server) handleSite(r *http.Request) (templ.Component, error) {
	host, err := proxy.NormalizeHost(r.FormValue("host"))
	if err == nil {
		err = s.b.SetSiteMode(host, r.FormValue("mode"))
	}
	st := s.b.State()
	v := sitesView(st)
	if err != nil {
		v.Err = err.Error()
	}
	res := s.refreshLast(st)
	if res.Host == "" {
		return views.SitesCard(v), nil
	}
	res.OOB = true
	return templ.Join(views.SitesCard(v), views.ResultsView(res)), nil
}

// ---- client side: used by other fdpi processes ------------------------------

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

// RequestOpenURL asks the running fdpi for a one-time link that opens a new
// window.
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
