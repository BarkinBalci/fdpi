package update

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "0.1.0", true},
		{"v0.1.1", "0.1.0", true},
		{"v1.0.0", "0.9.9", true},
		{"v0.1.0", "0.1.0", false},
		{"v0.1.0", "0.2.0", false},
		{"v0.1.0", "0.1.0-rc1", true},
		{"v0.1.0-rc1", "0.1.0", false},
		{"v0.1.0", "dev", false},
		{"garbage", "0.1.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// fakeGitHub stands in for api.github.com, reached through a test proxy.
func fakeGitHub(t *testing.T, body string) string {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(body))
	}))
	t.Cleanup(gh.Close)
	// A plain HTTP proxy that sends every request to the fake server.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "fdpi" {
			t.Errorf("User-Agent = %q, want just \"fdpi\"", r.Header.Get("User-Agent"))
		}
		if r.Method == http.MethodConnect {
			http.Error(w, "test proxy speaks plain HTTP only", http.StatusBadGateway)
			return
		}
		resp, err := http.Get(gh.URL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		buf := new(strings.Builder)
		b := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(b)
			buf.Write(b[:n])
			if err != nil {
				break
			}
		}
		w.Write([]byte(buf.String()))
	}))
	t.Cleanup(proxy.Close)
	return proxy.Listener.Addr().String()
}

func checker(t *testing.T, current, body string) *Checker {
	c := NewChecker(current, fakeGitHub(t, body))
	// The real check is HTTPS to api.github.com; tests use plain HTTP.
	c.client.Transport.(*http.Transport).DialContext = (&net.Dialer{}).DialContext
	return c
}

func TestCheck(t *testing.T) {
	old := latestURL
	defer func() { latestURL = old }()
	latestURL = "http://api.github.test/repos/BarkinBalci/fdpi/releases/latest"

	c := checker(t, "0.1.0", `{"tag_name":"v0.2.0","html_url":"https://github.com/BarkinBalci/fdpi/releases/tag/v0.2.0"}`)
	r, err := c.Check(context.Background())
	if err != nil || r == nil || r.Version != "0.2.0" || c.Latest() == nil {
		t.Fatalf("got %+v, %v", r, err)
	}

	c = checker(t, "0.2.0", `{"tag_name":"v0.2.0","html_url":"https://github.com/BarkinBalci/fdpi/releases/tag/v0.2.0"}`)
	if r, _ := c.Check(context.Background()); r != nil {
		t.Fatal("same version reported as an update")
	}

	c = checker(t, "0.1.0", `{"tag_name":"v0.2.0","html_url":"https://evil.example/fdpi.exe"}`)
	if r, err := c.Check(context.Background()); r != nil || err == nil {
		t.Fatal("a release link outside the fdpi repo must be refused")
	}

	c = checker(t, "dev", `{"tag_name":"v9.9.9","html_url":"https://github.com/BarkinBalci/fdpi/releases/tag/v9.9.9"}`)
	if r, _ := c.Check(context.Background()); r != nil {
		t.Fatal("development builds must not report updates")
	}
}
