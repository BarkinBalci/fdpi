package ui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/BarkinBalci/fdpi/internal/proxy"
)

type fakeBackend struct {
	paused bool
	quit   bool
}

func (f *fakeBackend) State() State                       { return State{Version: "test", Paused: f.paused} }
func (f *fakeBackend) SetPaused(p bool) error             { f.paused = p; return nil }
func (f *fakeBackend) ApplySettings(SettingsUpdate) error { return nil }
func (f *fakeBackend) SetAutostart(bool) error            { return nil }
func (f *fakeBackend) TestSite(context.Context, string) []proxy.TestResult {
	return []proxy.TestResult{{Mode: "both", OK: true}}
}
func (f *fakeBackend) ClearRecent()     {}
func (f *fakeBackend) OpenLog() error   { return nil }
func (f *fakeBackend) Quit()            { f.quit = true }
func (f *fakeBackend) Uninstall() error { return nil }

const addr = "127.0.0.1:8882"

func newTest() (*Server, *fakeBackend, http.Handler) {
	b := &fakeBackend{}
	s := NewServer(addr, "secret-token", b)
	return s, b, s.Handler()
}

func do(h http.Handler, method, target string, body string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+addr+target, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// openWindow follows a one-time open link and returns the session cookie.
func openWindow(t *testing.T, s *Server, h http.Handler) *http.Cookie {
	t.Helper()
	u, _ := url.Parse(s.OpenURL())
	w := do(h, "GET", "/open?"+u.RawQuery, "", nil)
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
	req := httptest.NewRequest("GET", "http://evil.example:8882/api/state", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("DNS-rebinding style request got %d", w.Code)
	}
}

func TestPageLockedWithoutOpenLink(t *testing.T) {
	_, _, h := newTest()
	w := do(h, "GET", "/", "", nil)
	if !strings.Contains(w.Body.String(), "Open fdpi from its icon") {
		t.Fatal("unsigned visitor should get the locked page")
	}
	if do(h, "GET", "/api/state", "", nil).Code != http.StatusForbidden {
		t.Fatal("API must refuse unsigned requests")
	}
}

func TestOpenLinkWorksOnce(t *testing.T) {
	s, _, h := newTest()
	u, _ := url.Parse(s.OpenURL())
	if w := do(h, "GET", "/open?"+u.RawQuery, "", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("first use: %d", w.Code)
	}
	if w := do(h, "GET", "/open?"+u.RawQuery, "", nil); w.Code == http.StatusSeeOther {
		t.Fatal("an open link must not work twice")
	}
	if w := do(h, "GET", "/open?code=guess", "", nil); w.Code == http.StatusSeeOther {
		t.Fatal("made-up code accepted")
	}
}

func TestSignedInPageAndAPI(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	if w := do(h, "GET", "/", "", nil, c); !strings.Contains(w.Body.String(), "Test a site") {
		t.Fatal("an unlocked window should get the control page")
	}
	if w := do(h, "POST", "/api/pause", `{"paused":true}`, map[string]string{"X-Fdpi": "1"}, c); w.Code != 200 || !b.paused {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
}

// A website the user visits can make the browser send a request with the
// session cookie, but not with our custom header or our Origin.
func TestCrossSiteRequestsRejected(t *testing.T) {
	s, b, h := newTest()
	c := openWindow(t, s, h)
	if w := do(h, "POST", "/api/pause", `{"paused":true}`, nil, c); w.Code != http.StatusForbidden || b.paused {
		t.Fatal("request without X-Fdpi header accepted")
	}
	hdr := map[string]string{"X-Fdpi": "1", "Origin": "https://evil.example"}
	if w := do(h, "POST", "/api/pause", `{"paused":true}`, hdr, c); w.Code != http.StatusForbidden || b.paused {
		t.Fatal("request from another origin accepted")
	}
}

func TestBearerForOtherProcesses(t *testing.T) {
	s, b, h := newTest()
	if w := do(h, "POST", "/api/open-url", "", map[string]string{"Authorization": "Bearer wrong"}); w.Code != http.StatusForbidden {
		t.Fatal("wrong token accepted")
	}
	w := do(h, "POST", "/api/open-url", "", map[string]string{"Authorization": "Bearer secret-token"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/open?code=") {
		t.Fatalf("open-url: %d %s", w.Code, w.Body)
	}
	// The page itself must not be able to mint open links.
	c := openWindow(t, s, h)
	if w := do(h, "POST", "/api/open-url", "", map[string]string{"X-Fdpi": "1"}, c); w.Code != http.StatusForbidden {
		t.Fatal("page could mint open links")
	}
	_ = b
}

func TestSecurityHeaders(t *testing.T) {
	_, _, h := newTest()
	w := do(h, "GET", "/", "", nil)
	for _, k := range []string{"Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options"} {
		if w.Header().Get(k) == "" {
			t.Errorf("missing %s", k)
		}
	}
}

func TestClientHelpers(t *testing.T) {
	b := &fakeBackend{}
	s := NewServer("", "secret-token", b)
	ts := httptest.NewServer(nil)
	defer ts.Close()
	s.addr = ts.Listener.Addr().String()
	ts.Config.Handler = s.Handler()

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
	resp, _ := http.Get(ts.URL + "/static/app.js")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "api(") {
		t.Fatal("static files not served")
	}
}
