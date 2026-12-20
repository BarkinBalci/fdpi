// Package views holds the control window's templ components and the data
// they show.
package views

import (
	"encoding/json"
	"strconv"

	"github.com/a-h/templ"
)

type Page struct {
	Version  string
	Status   Status
	Settings Settings
	Sites    Sites
}

// Sites is the site exceptions card.
type Sites struct {
	Rules []SiteRule // sorted by host
	Err   string     // why the last change wasn't saved
}

type SiteRule struct{ Host, Mode string }

// SiteModes in the order the exceptions card offers them: leaving a site
// alone is the most common exception.
var SiteModes = []string{"none", "tcp", "tlsrec", "both"}

func siteVals(host, mode string) string {
	b, _ := json.Marshal(map[string]string{"host": host, "mode": mode})
	return string(b)
}

// offerAllSites says whether a working method can become the default from
// the test results. Not for a site with its own exception: it would ignore
// the new default.
func offerAllSites(r Results, row Row) bool {
	return row.Mode != "none" && r.Rule == ""
}

// currentLabel marks the method a tested site uses now, saying when an
// exception chose it.
func currentLabel(r Results) string {
	if r.Rule != "" {
		return "this site"
	}
	return "current"
}

type Status struct {
	Paused bool
	Total  uint64
	Update string // a newer version, if one is out
}

type Settings struct {
	Mode         string
	DelayMs      int
	DoH          string
	Autostart    bool
	UpdateChecks bool
	Installed    bool
	PickCustom   bool   // "Custom" DNS chosen, address not typed yet
	Err          string // why the last change wasn't saved
	OOB          bool   // render as an htmx out-of-band swap
}

type Results struct {
	Host    string
	Rows    []Row
	Current string // the method this site uses now
	Rule    string // the site exception that sets Current, if any
	Err     string
	OOB     bool // render as an htmx out-of-band swap
}

type Row struct {
	Mode string
	OK   bool
	Ms   int64
	Err  string
}

// Modes in the order the method switch shows them.
var Modes = []string{"both", "tlsrec", "tcp", "none"}

// ModeLabel is a method's name in the switch.
func ModeLabel(m string) string {
	switch m {
	case "both":
		return "Both"
	case "tlsrec":
		return "TLS"
	case "tcp":
		return "TCP"
	case "none":
		return "Off"
	}
	return m
}

// modeName is a method's name in test results, where there's more room.
func modeName(m string) string {
	switch m {
	case "tlsrec":
		return "TLS records"
	case "tcp":
		return "TCP packets"
	case "none":
		return "No fdpi"
	}
	return ModeLabel(m)
}

type DNSOption struct{ URL, Label string }

var DNSPresets = []DNSOption{
	{"https://1.1.1.1/dns-query", "Cloudflare"},
	{"https://8.8.8.8/dns-query", "Google"},
	{"https://9.9.9.9/dns-query", "Quad9"},
	{"", "System"},
}

func IsPreset(url string) bool {
	for _, d := range DNSPresets {
		if d.URL == url {
			return true
		}
	}
	return false
}

func customDNS(url string) string {
	if IsPreset(url) {
		return ""
	}
	return url
}

// Tips explain each setting; they show on hover or keyboard focus.
var tips = map[string]string{
	"method": "How fdpi splits the site name. If a site stays blocked, try another.",
	"delay":  "Pause between split packets. Raise it if TCP doesn't work.",
	"dns":    "Encrypted DNS stops your provider faking answers to block sites.",
	"sites":  "These sites use their own method instead of the one above. example.com also covers its subdomains.",
}

func statusTitle(s Status) string {
	if s.Paused {
		return "Paused"
	}
	return "On"
}

func pauseLabel(s Status) string {
	if s.Paused {
		return "Resume"
	}
	return "Pause"
}

func pauseVals(s Status) string { return `{"paused":"` + strconv.FormatBool(!s.Paused) + `"}` }

func connections(n uint64) string {
	if n == 1 {
		return "1 connection"
	}
	return strconv.FormatUint(n, 10) + " connections"
}

func modeVals(m string) string {
	b, _ := json.Marshal(map[string]string{"mode": m})
	return string(b)
}

func resultText(r Row) string {
	if r.OK {
		return "✓ works"
	}
	return "✗ " + r.Err
}

func resultTime(r Row) string {
	if !r.OK {
		return ""
	}
	return strconv.FormatInt(r.Ms, 10) + " ms"
}

// Summary is the one-line verdict above the test results.
func Summary(r Results) string {
	var noneOK, currentOK bool
	var other string
	for _, row := range r.Rows {
		switch {
		case !row.OK:
		case row.Mode == "none":
			noneOK = true
		case row.Mode == r.Current:
			currentOK = true
		case other == "":
			other = row.Mode
		}
	}
	switch {
	case noneOK:
		return "Not blocked."
	case currentOK:
		return "Blocked, but fdpi gets through."
	case other != "":
		return "Blocked. " + modeName(other) + " gets through."
	}
	return "Couldn't get through."
}

func oobAttrs(oob bool) templ.Attributes {
	if oob {
		return templ.Attributes{"hx-swap-oob": "true"}
	}
	return templ.Attributes{}
}
