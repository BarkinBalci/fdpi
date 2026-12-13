// Package update checks GitHub for a newer fdpi release. It only tells the
// user: nothing is downloaded or installed automatically.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// latestURL is a variable only so tests can point it elsewhere.
var latestURL = "https://api.github.com/repos/BarkinBalci/fdpi/releases/latest"

const (
	// ReleasesPrefix is the only kind of link fdpi will open for an update.
	ReleasesPrefix = "https://github.com/BarkinBalci/fdpi/releases/"
)

// Release is a newer version and where to get it.
type Release struct {
	Version string // without the leading "v"
	URL     string
}

// Checker asks GitHub, through fdpi's own proxy, whether a newer release is
// out. Going through the proxy means the check gets the same splitting and
// encrypted DNS as everything else, so it works where GitHub is filtered.
type Checker struct {
	Current string // this build's version
	client  *http.Client

	mu     sync.Mutex
	latest *Release
}

func NewChecker(current, proxyAddr string) *Checker {
	tr := &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr}),
	}
	return &Checker{Current: current, client: &http.Client{Transport: tr, Timeout: 30 * time.Second}}
}

// Latest returns the newer release found by the last check, or nil.
func (c *Checker) Latest() *Release {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latest
}

// Check asks GitHub once and remembers a newer release, if there is one.
func (c *Checker) Check(ctx context.Context) (*Release, error) {
	if _, ok := parse(c.Current); !ok {
		return nil, nil // development builds don't check
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "fdpi") // nothing about the user
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var out struct {
		Tag        string `json:"tag_name"`
		URL        string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	if out.Draft || out.Prerelease || !Newer(out.Tag, c.Current) {
		return nil, nil
	}
	if !strings.HasPrefix(out.URL, ReleasesPrefix) {
		return nil, errors.New("unexpected release link")
	}
	r := &Release{Version: strings.TrimPrefix(out.Tag, "v"), URL: out.URL}
	c.mu.Lock()
	c.latest = r
	c.mu.Unlock()
	return r, nil
}

// Run checks a minute after start and then daily, while enabled says so,
// until ctx ends. found is called when a newer release turns up.
func (c *Checker) Run(ctx context.Context, enabled func() bool, found func(Release)) {
	wait := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 24 * time.Hour
		if !enabled() {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, time.Minute)
		r, err := c.Check(cctx)
		cancel()
		if err != nil {
			wait = time.Hour // try again sooner
			continue
		}
		if r != nil {
			found(*r)
		}
	}
}

// version is a parsed "vMAJOR.MINOR.PATCH[-pre]".
type version struct {
	n   [3]int
	pre string
}

func parse(s string) (version, bool) {
	s = strings.TrimPrefix(s, "v")
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var v version
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return version{}, false
		}
		v.n[i] = n
	}
	v.pre = pre
	return v, true
}

// Newer reports whether a is a later version than b. A pre-release comes
// before the release it leads up to.
func Newer(a, b string) bool {
	va, okA := parse(a)
	vb, okB := parse(b)
	if !okA || !okB {
		return false
	}
	for i := range 3 {
		if va.n[i] != vb.n[i] {
			return va.n[i] > vb.n[i]
		}
	}
	return va.pre == "" && vb.pre != ""
}
