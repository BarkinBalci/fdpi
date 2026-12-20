package ui

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BarkinBalci/fdpi/internal/ui/views"
)

// TestScreens writes the window's states as standalone HTML files, using
// the real templates and stylesheet, when FDPI_SCREENS names a folder. They
// are for the README screenshots:
//
//	FDPI_SCREENS=out go test ./internal/ui -run TestScreens
//	msedge --headless --screenshot=on.png --window-size=480,560 out/on.html
func TestScreens(t *testing.T) {
	dir := os.Getenv("FDPI_SCREENS")
	if dir == "" {
		t.Skip("set FDPI_SCREENS to a folder to write the screens")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.css", "chevron-light.svg", "chevron-dark.svg"} {
		b, err := staticFiles.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, name), b, 0o644)
	}

	settings := views.Settings{Mode: "both", DelayMs: 5, DoH: "https://1.1.1.1/dns-query", Autostart: true, UpdateChecks: true, Installed: true}
	results := views.Results{Host: "blocked.example", Current: "both", Rows: []views.Row{
		{Mode: "none", Err: "connection reset"},
		{Mode: "tlsrec", OK: true, Ms: 212},
		{Mode: "tcp", OK: true, Ms: 238},
		{Mode: "both", OK: true, Ms: 241},
	}}
	pages := map[string]views.Page{
		"on":     {Version: "0.1.0", Status: views.Status{Total: 1284}, Settings: settings},
		"paused": {Version: "0.1.0", Status: views.Status{Paused: true, Total: 1284}, Settings: settings},
		"test":   {Version: "0.1.0", Status: views.Status{Total: 1284}, Settings: settings},
	}
	for name, p := range pages {
		var b bytes.Buffer
		if err := views.Index(p).Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		if name == "test" {
			var r bytes.Buffer
			views.ResultsView(results).Render(context.Background(), &r)
			html = strings.Replace(html, `<div id="results"></div>`, r.String(), 1)
			html = strings.Replace(html, `placeholder="Test a site"`, `placeholder="Test a site" value="blocked.example"`, 1)
		}
		html = strings.ReplaceAll(html, `href="/static/app.css"`, `href="app.css"`)
		for _, drop := range []string{
			`<link rel="icon" href="/favicon.ico">`,
			`<script src="/static/vendor/htmx.min.js" defer></script>`,
			`<script src="/static/app.js" defer></script>`,
		} {
			html = strings.ReplaceAll(html, drop, "")
		}
		if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
