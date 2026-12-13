package config

import (
	"path/filepath"
	"testing"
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
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != c {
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
