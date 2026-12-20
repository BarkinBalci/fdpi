package config

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/BarkinBalci/fdpi/internal/proxy"
)

func TestLoadMissingGivesDefaultsAndToken(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "none.json"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != "both" || c.ProxyAddr != "127.0.0.1:8881" || len(c.Token) != 64 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	c := Default()
	c.Token = NewToken()
	c.Mode, c.DelayMs, c.Paused, c.DoH = "tlsrec", 40, true, ""
	c.Sites = map[string]string{"example.com": "tcp", "other.example": "none"}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, c) {
		t.Fatalf("got %+v, want %+v", got, c)
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]func(*Config){
		"mode":         func(c *Config) { c.Mode = "magic" },
		"delay":        func(c *Config) { c.DelayMs = 5000 },
		"plain dns":    func(c *Config) { c.DoH = "http://1.1.1.1/dns-query" },
		"public proxy": func(c *Config) { c.ProxyAddr = "0.0.0.0:8881" },
		"public ui":    func(c *Config) { c.UIAddr = "192.168.1.5:8882" },
		"site mode":    func(c *Config) { c.Sites = map[string]string{"example.com": "magic"} },
		"site name":    func(c *Config) { c.Sites = map[string]string{"https://Example.com/": "tcp"} },
		"site ip":      func(c *Config) { c.Sites = map[string]string{"1.2.3.4": "tcp"} },
	}
	for name, mutate := range bad {
		c := Default()
		mutate(&c)
		if c.Validate() == nil {
			t.Errorf("%s: invalid config accepted", name)
		}
	}
	if err := Default().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestWithSite(t *testing.T) {
	base := Default()
	c := base.WithSite("example.com", "tcp")
	if base.Sites != nil {
		t.Fatal("WithSite changed the original")
	}
	if got := c.ProxySettings().ModeFor("www.example.com"); got != proxy.ModeTCP {
		t.Fatalf("www.example.com uses %v, want tcp", got)
	}
	if got := c.ProxySettings().ModeFor("example.org"); got != proxy.ModeBoth {
		t.Fatalf("example.org uses %v, want the default", got)
	}
	if c = c.WithSite("example.com", ""); c.Sites != nil {
		t.Fatalf("removing the last site left %v", c.Sites)
	}
}
