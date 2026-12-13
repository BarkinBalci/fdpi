// Package views holds the control page's templ components and the data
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
	Recent   Recent
}

type Status struct {
	Paused bool
	Total  uint64
}

type Settings struct {
	Mode      string
	DelayMs   int
	DoH       string
	Autostart bool
	Installed bool
	Message   string // shown next to Save: "Saved" or what went wrong
	Failed    bool
	OOB       bool // render as an htmx out-of-band swap
}

type Results struct {
	Host    string
	Rows    []Row
	Current string // the mode in use
	Err     string
}

type Row struct {
	Mode string
	OK   bool
	Ms   int64
	Err  string
}

type Recent struct {
	Events []Event
}

type Event struct {
	Host   string
	Time   string
	Failed bool
}

// Modes in the order the settings list shows them.
var Modes = []string{"both", "tlsrec", "tcp", "none"}

func ModeLabel(m string) string {
	switch m {
	case "both":
		return "Both"
	case "tlsrec":
		return "TLS records"
	case "tcp":
		return "TCP packets"
	case "none":
		return "Off"
	}
	return m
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
		return "✓ " + strconv.FormatInt(r.Ms, 10) + " ms"
	}
	return "✗ " + r.Err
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
		return "Blocked. " + ModeLabel(other) + " gets through."
	}
	return "Couldn't get through."
}

func oobAttrs(oob bool) templ.Attributes {
	if oob {
		return templ.Attributes{"hx-swap-oob": "true"}
	}
	return templ.Attributes{}
}
