// Package app is fdpi running in the background: the proxy, the control
// page and the tray icon, kept in step with the Windows proxy setting.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"github.com/BarkinBalci/fdpi/internal/config"
	"github.com/BarkinBalci/fdpi/internal/install"
	"github.com/BarkinBalci/fdpi/internal/platform"
	"github.com/BarkinBalci/fdpi/internal/proxy"
	"github.com/BarkinBalci/fdpi/internal/tray"
	"github.com/BarkinBalci/fdpi/internal/ui"
)

type Options struct {
	Version string
	// Open shows the control page once fdpi is up.
	Open bool
	// NoSystemProxy leaves the Windows proxy setting alone (for testing).
	NoSystemProxy bool
	// Verbose logs every connection, including site names.
	Verbose bool
}

type App struct {
	opts    Options
	paths   install.Paths
	started time.Time

	proxy *proxy.Proxy
	ui    *ui.Server
	tray  *tray.Tray

	mu      sync.Mutex
	cfg     config.Config
	restore func() // puts the Windows proxy setting back; nil when not set

	quitOnce sync.Once
	done     chan struct{}
}

// Run starts fdpi and blocks until it quits. If fdpi is already running, it
// opens that instance's window instead.
func Run(o Options) error {
	paths, err := install.GetPaths()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		return err
	}
	first, err := platform.ClaimSingleInstance(install.MutexName)
	if err != nil {
		return err
	}
	if !first {
		return OpenRunning()
	}

	if f, err := openLog(paths.Log); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	log.Printf("fdpi %s starting", o.Version)

	cfg, err := config.Load(paths.Config)
	if err != nil {
		log.Printf("settings unreadable, using defaults: %v", err)
		cfg = config.Default()
		cfg.Token = config.NewToken()
	}
	if err := config.Save(paths.Config, cfg); err != nil {
		log.Printf("could not save settings: %v", err)
	}

	a := &App{opts: o, paths: paths, started: time.Now(), cfg: cfg, done: make(chan struct{})}
	a.proxy = proxy.New(cfg.ProxySettings(), cfg.Resolver())
	a.proxy.Verbose = o.Verbose

	proxyLn, err := net.Listen("tcp", cfg.ProxyAddr)
	if err != nil {
		platform.Error("fdpi", fmt.Sprintf("fdpi couldn't start: another program is using %s.\n\n%v", cfg.ProxyAddr, err))
		return err
	}
	uiLn, err := net.Listen("tcp", cfg.UIAddr)
	if err != nil {
		proxyLn.Close()
		platform.Error("fdpi", fmt.Sprintf("fdpi couldn't start: another program is using %s.\n\n%v", cfg.UIAddr, err))
		return err
	}
	a.ui = ui.NewServer(cfg.UIAddr, cfg.Token, a)
	// Created before anything can call SetPaused or Quit.
	a.tray = tray.New(o.Version, cfg.Paused, tray.Callbacks{
		Open:          a.openWindow,
		TogglePause:   func() { a.SetPaused(!a.isPaused()) },
		OpenLog:       func() { a.OpenLog() },
		Quit:          a.Quit,
		SessionEnding: a.sessionEnding,
	})
	go a.proxy.Serve(proxyLn)
	go a.ui.Serve(uiLn)

	if !cfg.Paused {
		if err := a.enableSystemProxy(); err != nil {
			log.Printf("could not set the Windows proxy: %v", err)
		}
	}

	if o.Open {
		go a.openWindow()
	}
	log.Printf("running: proxy on %s, control page on %s", cfg.ProxyAddr, cfg.UIAddr)

	if err := a.tray.Run(); err != nil {
		// No tray (e.g. no desktop shell): keep working without the icon.
		log.Printf("tray icon unavailable: %v", err)
		<-a.done
	}
	a.Quit() // if the tray closed on its own
	proxyLn.Close()
	uiLn.Close()
	log.Printf("fdpi stopped")
	return nil
}

// OpenRunning opens the window of the fdpi that is already running.
func OpenRunning() error {
	paths, err := install.GetPaths()
	if err != nil {
		return err
	}
	cfg, err := config.Load(paths.Config)
	if err != nil {
		return err
	}
	url, err := ui.RequestOpenURL(cfg.UIAddr, cfg.Token)
	if err != nil {
		platform.Error("fdpi", "fdpi is running but didn't answer. Try quitting it from its tray icon and starting it again.")
		return err
	}
	return platform.OpenAppWindow(url)
}

func (a *App) openWindow() {
	if err := platform.OpenAppWindow(a.ui.OpenURL()); err != nil {
		log.Printf("could not open the window: %v", err)
	}
}

func (a *App) isPaused() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Paused
}

// enableSystemProxy and disableSystemProxy must be called with a.mu held,
// or before other goroutines start.
func (a *App) enableSystemProxy() error {
	if a.opts.NoSystemProxy || a.restore != nil {
		return nil
	}
	restore, err := platform.EnableSystemProxy(a.cfg.ProxyAddr)
	if err != nil {
		return err
	}
	a.restore = restore
	return nil
}

func (a *App) disableSystemProxy() {
	if a.restore != nil {
		a.restore()
		a.restore = nil
	}
}

func (a *App) saveLocked() {
	if err := config.Save(a.paths.Config, a.cfg); err != nil {
		log.Printf("could not save settings: %v", err)
	}
}

// ---- ui.Backend -------------------------------------------------------------

func (a *App) State() ui.State {
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()
	total, failed, recent := a.proxy.Stats.Snapshot()
	return ui.State{
		Version:   a.opts.Version,
		Paused:    cfg.Paused,
		Mode:      cfg.Mode,
		DelayMs:   cfg.DelayMs,
		DoH:       cfg.DoH,
		Autostart: platform.AutostartEnabled(install.AppName),
		Installed: install.IsInstalledCopy(),
		ProxyAddr: cfg.ProxyAddr,
		StartedAt: a.started,
		Total:     total,
		Failed:    failed,
		Recent:    recent,
	}
}

func (a *App) SetPaused(p bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p == a.cfg.Paused {
		return nil
	}
	if p {
		a.disableSystemProxy()
	} else if err := a.enableSystemProxy(); err != nil {
		return fmt.Errorf("could not set the Windows proxy: %w", err)
	}
	a.cfg.Paused = p
	a.saveLocked()
	a.tray.SetPaused(p)
	log.Printf("paused=%v", p)
	return nil
}

func (a *App) ApplySettings(u ui.SettingsUpdate) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := a.cfg
	next.Mode, next.DelayMs, next.DoH = u.Mode, u.DelayMs, u.DoH
	if err := next.Validate(); err != nil {
		return err
	}
	dnsChanged := next.DoH != a.cfg.DoH
	a.cfg = next
	a.saveLocked()
	a.proxy.SetSettings(next.ProxySettings())
	if dnsChanged {
		a.proxy.SetResolver(next.Resolver())
	}
	log.Printf("settings: mode=%s delay=%dms dns=%q", next.Mode, next.DelayMs, next.DoH)
	return nil
}

func (a *App) SetAutostart(enabled bool) error {
	if !install.IsInstalledCopy() {
		return errors.New("only an installed fdpi can start at sign-in")
	}
	if enabled {
		return platform.SetAutostart(install.AppName, install.AutostartCommand(a.paths))
	}
	return platform.RemoveAutostart(install.AppName)
}

func (a *App) TestSite(ctx context.Context, host string) []proxy.TestResult {
	return a.proxy.TestSite(ctx, host)
}

func (a *App) ClearRecent() { a.proxy.Stats.Clear() }

func (a *App) OpenLog() error { return platform.ShellOpen(a.paths.Log) }

func (a *App) Uninstall() error {
	if !install.IsInstalledCopy() {
		return errors.New("this copy of fdpi isn't installed")
	}
	// The uninstaller asks this process to quit, then removes everything.
	return install.UninstallFromTemp(false)
}

// Quit puts the proxy setting back and stops fdpi.
func (a *App) Quit() {
	a.quitOnce.Do(func() {
		a.mu.Lock()
		a.disableSystemProxy()
		a.mu.Unlock()
		close(a.done)
		a.tray.Close()
	})
}

// sessionEnding runs when Windows signs out or shuts down: put the proxy
// setting back now, because the process may be killed any moment. The
// setting stays "not paused", so the next start turns it on again.
func (a *App) sessionEnding() {
	a.mu.Lock()
	a.disableSystemProxy()
	a.mu.Unlock()
	log.Printf("Windows session ending")
}

// openLog opens the log for appending, starting over past 1 MB so it never
// grows without bound.
func openLog(path string) (*os.File, error) {
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		flags |= os.O_TRUNC
	}
	return os.OpenFile(path, flags, 0o600)
}
