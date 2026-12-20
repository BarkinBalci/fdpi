// Package config loads and saves fdpi's settings file.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/BarkinBalci/fdpi/internal/proxy"
)

// Config is what fdpi remembers between runs.
type Config struct {
	Mode    string `json:"mode"`
	DelayMs int    `json:"delayMs"`
	// DoH is the DNS-over-HTTPS URL; empty means the system's DNS.
	DoH    string `json:"doh"`
	Paused bool   `json:"paused"`
	// NoUpdateCheck turns off the daily check for a newer release.
	NoUpdateCheck bool `json:"noUpdateCheck"`
	// Sites maps a hostname to the mode it uses instead of Mode. Only sites
	// the user added are kept here, never sites they visited.
	Sites map[string]string `json:"sites,omitempty"`

	ProxyAddr string `json:"proxyAddr"`
	UIAddr    string `json:"uiAddr"`
	// Token guards the control page, so other websites can't drive it.
	Token string `json:"token"`
}

func Default() Config {
	return Config{
		Mode:      "both",
		DelayMs:   5,
		DoH:       "https://1.1.1.1/dns-query",
		ProxyAddr: "127.0.0.1:8881",
		UIAddr:    "127.0.0.1:8882",
	}
}

// Load reads path, filling in defaults for anything missing. A missing file
// is not an error. A token is created if there is none; call Save to keep it.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if err == nil {
		if err := json.Unmarshal(b, &c); err != nil {
			return Default(), fmt.Errorf("%s: %w", path, err)
		}
	}
	if c.Token == "" {
		c.Token = NewToken()
	}
	if err := c.Validate(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Save writes the config atomically, so a crash never leaves half a file.
func Save(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func NewToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (c Config) Validate() error {
	if _, err := proxy.ParseMode(c.Mode); err != nil {
		return err
	}
	for host, mode := range c.Sites {
		if h, err := proxy.NormalizeHost(host); err != nil || h != host {
			return fmt.Errorf("site %q: enter a site name like example.com", host)
		}
		if _, err := proxy.ParseMode(mode); err != nil {
			return fmt.Errorf("site %s: %w", host, err)
		}
	}
	if c.DelayMs < 0 || c.DelayMs > 1000 {
		return errors.New("delay must be between 0 and 1000 ms")
	}
	if c.DoH != "" {
		u, err := url.Parse(c.DoH)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("DNS server must be an https:// URL")
		}
	}
	for _, a := range []string{c.ProxyAddr, c.UIAddr} {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			return fmt.Errorf("bad address %q", a)
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("address %q must be on 127.0.0.1", a)
		}
	}
	return nil
}

// ProxySettings converts the config into what the proxy needs.
func (c Config) ProxySettings() proxy.Settings {
	m, _ := proxy.ParseMode(c.Mode)
	s := proxy.Settings{Mode: m, Delay: time.Duration(c.DelayMs) * time.Millisecond}
	if len(c.Sites) > 0 {
		s.Sites = make(map[string]proxy.Mode, len(c.Sites))
		for host, mode := range c.Sites {
			s.Sites[host], _ = proxy.ParseMode(mode)
		}
	}
	return s
}

// WithSite returns a copy of c where host uses mode, or follows Mode again
// when mode is empty. c itself is left alone.
func (c Config) WithSite(host, mode string) Config {
	sites := make(map[string]string, len(c.Sites)+1)
	for h, m := range c.Sites {
		sites[h] = m
	}
	if mode == "" {
		delete(sites, host)
	} else {
		sites[host] = mode
	}
	if len(sites) == 0 {
		sites = nil
	}
	c.Sites = sites
	return c
}

// Resolver returns the DNS resolver the config asks for.
func (c Config) Resolver() proxy.Resolver {
	if c.DoH == "" {
		return proxy.SystemResolver{}
	}
	return proxy.NewDoHResolver(c.DoH)
}
