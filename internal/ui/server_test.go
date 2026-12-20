package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/BarkinBalci/fdpi/internal/proxy"
)

type fakeBackend struct {
	st         State
	quit       bool
	openedNews bool
}

func (f *fakeBackend) State() State               { return f.st }
func (f *fakeBackend) SetPaused(p bool) error     { f.st.Paused = p; return nil }
func (f *fakeBackend) SetAutostart(on bool) error { f.st.Autostart = on; return nil }
func (f *fakeBackend) OpenUpdate() error          { f.openedNews = true; return nil }
func (f *fakeBackend) OpenLog() error             { return nil }
func (f *fakeBackend) Quit()                      { f.quit = true }
func (f *fakeBackend) Uninstall() error           { return nil }
func (f *fakeBackend) ApplySettings(u SettingsUpdate) error {
	if u.DelayMs < 0 {
		return errBad
	}
	f.st.Mode, f.st.DelayMs, f.st.DoH, f.st.UpdateChecks = u.Mode, u.DelayMs, u.DoH, u.UpdateChecks
	return nil
}
func (f *fakeBackend) SetSiteMode(host, mode string) error {
	if _, err := proxy.ParseMode(mode); mode != "" && err != nil {
		return err
	}
	sites := map[string]string{}
	for h, m := range f.st.Sites {
		sites[h] = m
	}
	if mode == "" {
		delete(sites, host)
	} else {
		sites[host] = mode
	}
	f.st.Sites = sites
	return nil
}
func (f *fakeBackend) TestSite(context.Context, string) []proxy.TestResult {
	return []proxy.TestResult{
		{Mode: "none", Err: "connection reset"},
		{Mode: "tlsrec", OK: true, Ms: 120},
		{Mode: "tcp", Err: "<script>alert(1)</script>"},
		{Mode: "both", Err: "timed out"},
	}
}

var errBad = &badErr{}

type badErr struct{}

func (*badErr) Error() string { return "delay must be between 0 and 1000 ms" }

const addr = "127.0.0.1:8882"

func newTest() (*Server, *fakeBackend, http.Handler) {
	b := &fakeBackend{st: State{Version: "test", Mode: "both", DelayMs: 5, DoH: "https://1.1.1.1/dns-query", Installed: true}}
	s := NewServer(addr, "secret-token", b)
	return s, b, s.Handler()
}

type req struct {
	method, path string
	form         url.Values
	hdr          map[string]string
	cookie       *http.Cookie
}

func do(h http.Handler, q req) *httptest.ResponseRecorder {
	var body io.Reader
	if q.form != nil {
		body = strings.NewReader(q.form.Encode())
	}
	r := httptest.NewRequest(q.method, "http://"+addr+q.path, body)
	if q.form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range q.hdr {
		r.Header.Set(k, v)
	}
	if q.cookie != nil {
		r.AddCookie(q.cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// htmxPost is what fdpi's own window sends.
func htmxPost(path string, form url.Values, c *http.Cookie) req {
	return req{method: "POST", path: path, form: form, cookie: c,
		hdr: map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "same-origin"}}
}

// openWindow follows a one-time open link and returns the session cookie.
func openWindow(t *testing.T, s *Server, h http.Handler) *http.Cookie {
	t.Helper()
	u, _ := url.Parse(s.OpenURL())
	w := do(h, req{method: "GET", path: "/open?" + u.RawQuery})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("open link: %d", w.Code)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Fatal("session cookie must be HttpOnly and SameSite=Strict")
			}
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func TestWrongHostRejected(t *testing.T) {
	_, _, h := newTest()
	r := httptest.NewRequest("GET", "http://evil.example:8882/status", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("DNS-rebinding style request got %d", w.Code)
	}
}

func TestLockedWithoutOpenLink(t *testing.T) {
	_, _, h := newTest()
	if w := do(h, req{method: "GET", path: "/"}); !strings.Contains(w.Body.String(), "Open fdpi from its tray icon") {
		t.Fatal("visitor without an open link should get the locked page")
	}
	if w := do(h, req{method: "GET", path: "/status"}); w.Code != http.StatusForbidden {
		t.Fatal("parts of the page must be refused without the session")
	}
}

func TestOpenLinkWorksOnce(t *testing.T) {
	s, _, h := newTest()
	u, _ := url.Parse(s.OpenURL())
	if w := do(h, req{method: "GET", path: "/open?" + u.RawQuery}); w.Code != http.StatusSeeOther {
		t.Fatalf("first use: %d", w.Code)
	}
	if w := do(h, req{method: "GET", path: "/open?" + u.RawQuery}); w.Code == http.StatusSeeOther {
		t.Fatal("an open link must not work twice")
	}
	if w := do(h, req{method: "GET", path: "/open?code=guess"}); w.Code == http.StatusSeeOther {
		t.Fatal("made-up code accepted")
	}
}

func TestPageAndPause(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	page := do(h, req{method: "GET", path: "/", cookie: c}).Body.String()
	for _, want := range []string{"Test a site", "Method", "Check for updates", "Start at sign-in", "role=\"tooltip\"", "/static/vendor/htmx.min.js"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "Recent") {
		t.Error("the window must not list recent sites")
	}
	w := do(h, htmxPost("/pause", url.Values{"paused": {"true"}}, c))
	if w.Code != 200 || !b.st.Paused || !strings.Contains(w.Body.String(), "Resume") {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
}

// A site the user visits can make the browser send the session cookie, but
// not htmx's header, and the browser marks it cross-site.
func TestCrossSiteRequestsRejected(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	form := url.Values{"paused": {"true"}}
	noHeader := req{method: "POST", path: "/pause", form: form, cookie: c, hdr: map[string]string{"Sec-Fetch-Site": "same-origin"}}
	if w := do(h, noHeader); w.Code != http.StatusForbidden || b.st.Paused {
		t.Fatal("POST without HX-Request accepted")
	}
	cross := htmxPost("/pause", form, c)
	cross.hdr["Sec-Fetch-Site"] = "cross-site"
	if w := do(h, cross); w.Code != http.StatusForbidden || b.st.Paused {
		t.Fatal("cross-site POST accepted")
	}
	foreign := htmxPost("/pause", form, c)
	delete(foreign.hdr, "Sec-Fetch-Site")
	foreign.hdr["Origin"] = "https://evil.example"
	if w := do(h, foreign); w.Code != http.StatusForbidden || b.st.Paused {
		t.Fatal("POST from a foreign origin accepted")
	}
}

func TestSettings(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	form := url.Values{"mode": {"tcp"}, "delayMs": {"40"}, "dns": {"custom"}, "dnsCustom": {"https://dns.example/dns-query"}, "autostart": {"on"}, "updates": {"on"}}
	w := do(h, htmxPost("/settings", form, c))
	if w.Code != 200 || b.st.Mode != "tcp" || b.st.DelayMs != 40 || b.st.DoH != "https://dns.example/dns-query" || !b.st.Autostart || !b.st.UpdateChecks {
		t.Fatalf("settings not applied: %+v", b.st)
	}
	if strings.Contains(w.Body.String(), `role="alert"`) {
		t.Fatal("a good change should show no error")
	}
	form.Del("updates")
	do(h, htmxPost("/settings", form, c))
	if b.st.UpdateChecks {
		t.Fatal("unticking Check for updates should turn it off")
	}
	form.Set("delayMs", "abc")
	if w := do(h, htmxPost("/settings", form, c)); !strings.Contains(w.Body.String(), "delay must be") {
		t.Fatal("bad input should explain itself")
	}
}

// Picking "Custom" DNS before typing an address must not lose the current
// server or show an error.
func TestCustomDNSPending(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	form := url.Values{"mode": {"both"}, "delayMs": {"5"}, "dns": {"custom"}, "dnsCustom": {""}}
	w := do(h, htmxPost("/settings", form, c)).Body.String()
	if b.st.DoH != "https://1.1.1.1/dns-query" {
		t.Fatalf("DNS changed to %q", b.st.DoH)
	}
	if strings.Contains(w, `role="alert"`) || !strings.Contains(w, `value="custom" selected`) {
		t.Fatalf("form: %s", w)
	}
}

func TestSiteTestAndUse(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	w := do(h, htmxPost("/test", url.Values{"host": {"https://Blocked.example/page"}}, c))
	body := w.Body.String()
	if !strings.Contains(body, "Blocked. TLS records gets through.") || !strings.Contains(body, "/mode") || strings.Contains(body, "<script>alert") {
		t.Fatalf("results: %s", body)
	}
	w = do(h, htmxPost("/mode", url.Values{"mode": {"tlsrec"}}, c))
	if b.st.Mode != "tlsrec" || !strings.Contains(w.Body.String(), "hx-swap-oob") || !strings.Contains(w.Body.String(), "current") {
		t.Fatalf("use mode: %s", w.Body)
	}
	if w := do(h, htmxPost("/test", url.Values{"host": {"not a host"}}, c)); !strings.Contains(w.Body.String(), "site name") {
		t.Fatal("bad host should explain itself")
	}
}

func TestSiteExceptions(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	if body := do(h, req{method: "GET", path: "/", cookie: c}).Body.String(); !strings.Contains(body, `id="sites"`) || strings.Contains(body, `class="rules"`) {
		t.Fatal("page should show an empty exceptions card")
	}

	// From the test results: the site gets its own method, the default stays.
	do(h, htmxPost("/test", url.Values{"host": {"blocked.example"}}, c))
	w := do(h, htmxPost("/site", url.Values{"host": {"blocked.example"}, "mode": {"tlsrec"}}, c)).Body.String()
	if b.st.Sites["blocked.example"] != "tlsrec" || b.st.Mode != "both" {
		t.Fatalf("site rule not applied: %+v", b.st)
	}
	if !strings.Contains(w, "Remove blocked.example") || !strings.Contains(w, "hx-swap-oob") || !strings.Contains(w, "this site") {
		t.Fatalf("site rule: %s", w)
	}
	if strings.Contains(w, "All sites") {
		t.Fatal("a site with its own method should not offer to change the default")
	}

	// From the card: a parent domain covers subdomains in test results.
	do(h, htmxPost("/site", url.Values{"host": {"https://Example.com/x"}, "mode": {"none"}}, c))
	if b.st.Sites["example.com"] != "none" {
		t.Fatalf("site not normalized: %v", b.st.Sites)
	}
	if w := do(h, htmxPost("/test", url.Values{"host": {"www.example.com"}}, c)).Body.String(); !strings.Contains(w, "this site") {
		t.Fatalf("subdomain should use its parent's exception: %s", w)
	}

	do(h, htmxPost("/site", url.Values{"host": {"blocked.example"}, "mode": {""}}, c))
	if _, ok := b.st.Sites["blocked.example"]; ok {
		t.Fatal("Remove should drop the exception")
	}
	for _, bad := range []url.Values{{"host": {"not a host"}, "mode": {"tcp"}}, {"host": {"ok.example"}, "mode": {"magic"}}} {
		if w := do(h, htmxPost("/site", bad, c)).Body.String(); !strings.Contains(w, `role="alert"`) {
			t.Fatalf("bad input %v should explain itself: %s", bad, w)
		}
	}
}

func TestUpdateLink(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	if strings.Contains(do(h, req{method: "GET", path: "/status", cookie: c}).Body.String(), "Update available") {
		t.Fatal("no update yet, nothing to show")
	}
	b.st.Update = "0.2.0"
	if !strings.Contains(do(h, req{method: "GET", path: "/status", cookie: c}).Body.String(), "Update available: 0.2.0") {
		t.Fatal("update not shown")
	}
	do(h, htmxPost("/update", nil, c))
	if !b.openedNews {
		t.Fatal("update link didn't open the release")
	}
}

func TestBearerForOtherProcesses(t *testing.T) {
	s, _, h := newTest()
	if w := do(h, req{method: "POST", path: "/api/open-url", hdr: map[string]string{"Authorization": "Bearer wrong"}}); w.Code != http.StatusForbidden {
		t.Fatal("wrong token accepted")
	}
	w := do(h, req{method: "POST", path: "/api/open-url", hdr: map[string]string{"Authorization": "Bearer secret-token"}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/open?code=") {
		t.Fatalf("open-url: %d %s", w.Code, w.Body)
	}
	// The window itself must not be able to mint open links.
	c := openWindow(t, s, h)
	if w := do(h, htmxPost("/api/open-url", nil, c)); w.Code != http.StatusForbidden {
		t.Fatal("window could mint open links")
	}
}

func TestSecurityHeaders(t *testing.T) {
	_, _, h := newTest()
	w := do(h, req{method: "GET", path: "/"})
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"script-src 'self'", "frame-ancestors 'none'", "default-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe") {
		t.Error("CSP must not allow unsafe-inline or unsafe-eval")
	}
}

// The vendored htmx must stay byte-for-byte what was reviewed.
func TestVendoredHTMXUnchanged(t *testing.T) {
	b, err := staticFiles.ReadFile("static/vendor/htmx.min.js")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	const want = "0998b6b56e262ba1fd9f5e54103451e94ce3c79911a9a58edf4881b59b14013b"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("htmx.min.js changed: sha256 %s", got)
	}
}

func TestClientHelpers(t *testing.T) {
	b := &fakeBackend{}
	ts := httptest.NewUnstartedServer(nil)
	s := NewServer(ts.Listener.Addr().String(), "secret-token", b)
	ts.Config.Handler = s.Handler()
	ts.Start()
	defer ts.Close()

	u, err := RequestOpenURL(s.addr, "secret-token")
	if err != nil || !strings.HasPrefix(u, "http://"+s.addr+"/open?code=") {
		t.Fatalf("RequestOpenURL = %q, %v", u, err)
	}
	if _, err := RequestOpenURL(s.addr, "wrong"); err == nil {
		t.Fatal("wrong token accepted")
	}
	if err := RequestQuit(s.addr, "secret-token"); err != nil {
		t.Fatal(err)
	}
}
