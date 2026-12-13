// Command fdpi gets around internet blocking that reads the site name from
// connections (TLS SNI or the HTTP Host header).
//
// Double-click it to install. Once installed it runs in the background with
// an icon next to the clock. See `fdpi help` for the command-line modes.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BarkinBalci/fdpi/internal/app"
	"github.com/BarkinBalci/fdpi/internal/config"
	"github.com/BarkinBalci/fdpi/internal/install"
	"github.com/BarkinBalci/fdpi/internal/platform"
	"github.com/BarkinBalci/fdpi/internal/proxy"
)

// version is set by the release build.
var version = "dev"

const usage = `fdpi gets around internet blocking that reads site names.

Double-click fdpi.exe to install it. Or, from a terminal:

  fdpi install              install for this user and start it
  fdpi uninstall [--quiet]  remove it from this computer
  fdpi run [--open] [-v]    run in the background with a tray icon
  fdpi proxy [flags]        run in this terminal only (see fdpi proxy -h)
  fdpi version              print the version
`

func main() {
	platform.Init()
	args := os.Args[1:]
	if len(args) > 0 {
		platform.AttachParentConsole() // release builds have no console of their own
	}
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "":
		err = doubleClicked()
	case "run":
		err = runCmd(args)
	case "install":
		err = installCmd()
	case "uninstall":
		err = uninstallCmd(args)
	case "proxy":
		err = proxyCmd(args)
	case "version", "--version":
		fmt.Println("fdpi", version)
	case "help", "-h", "--help", "/?":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// doubleClicked handles fdpi.exe started with no arguments: the installed
// copy (from the Start menu) runs or shows its window; a downloaded copy
// offers to install.
func doubleClicked() error {
	if install.IsInstalledCopy() {
		return app.Run(app.Options{Version: version, Open: true})
	}
	installed, ok := install.Installed()
	if !ok {
		if platform.Ask("Install fdpi", fmt.Sprintf(
			"Install fdpi %s?\n\n"+
				"fdpi helps you reach sites that are blocked by reading their names from your connections. It will:\n\n"+
				"•  start automatically when you sign in\n"+
				"•  set Windows to send browser traffic through it (on this computer only)\n\n"+
				"No admin rights needed. You can pause or uninstall it at any time.", version)) {
			return installWithDialogs()
		}
		return nil
	}

	action := "update fdpi to " + version
	if installed == version {
		action = "reinstall fdpi " + version
	}
	switch platform.AskYesNoCancel("fdpi", fmt.Sprintf(
		"fdpi %s is installed on this computer.\n\n"+
			"Yes:  %s\n"+
			"No:  uninstall fdpi\n"+
			"Cancel:  do nothing", installed, action)) {
	case platform.AnswerYes:
		return installWithDialogs()
	case platform.AnswerNo:
		if !platform.Ask("Uninstall fdpi", "Remove fdpi from this computer? Windows goes back to a direct connection.") {
			return nil
		}
		if err := install.Uninstall(); err != nil {
			platform.Error("fdpi", "Uninstall didn't finish:\n\n"+err.Error())
			return err
		}
		platform.Info("fdpi", "fdpi was removed from this computer.")
	}
	return nil
}

func installWithDialogs() error {
	if err := install.Install(version); err != nil {
		platform.Error("fdpi", "fdpi couldn't be installed:\n\n"+err.Error())
		return err
	}
	platform.Info("fdpi is installed", "fdpi is running. Its icon is next to the clock: you may need to click the ^ arrow to see it.\n\nClick the icon to open fdpi.")
	return nil
}

func runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	open := fs.Bool("open", false, "show the window once running")
	verbose := fs.Bool("v", false, "log every connection, including site names")
	fs.Parse(args)
	return app.Run(app.Options{
		Version:       version,
		Open:          *open,
		Verbose:       *verbose,
		NoSystemProxy: os.Getenv("FDPI_NO_SYSPROXY") == "1",
	})
}

func installCmd() error {
	if err := install.Install(version); err != nil {
		return err
	}
	p, _ := install.GetPaths()
	fmt.Printf("fdpi %s installed to %s and running.\n", version, p.Dir)
	return nil
}

func uninstallCmd(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	quiet := fs.Bool("quiet", false, "no dialogs")
	fromTemp := fs.Bool("from-temp", false, "internal: running from a temporary copy")
	fs.Parse(args)

	if install.IsInstalledCopy() {
		// This file is about to be deleted; continue from a temporary copy.
		return install.UninstallFromTemp(*quiet)
	}
	err := install.Uninstall()
	if *fromTemp {
		if self, e := os.Executable(); e == nil {
			platform.DeleteAfterExit(self)
		}
	}
	switch {
	case err != nil && !*quiet:
		platform.Error("fdpi", "Uninstall didn't finish:\n\n"+err.Error())
	case err == nil && !*quiet:
		platform.Info("fdpi", "fdpi was removed from this computer.")
	}
	if err == nil {
		fmt.Println("fdpi uninstalled.")
	}
	return err
}

// proxyCmd runs just the proxy in this terminal, logging to it, until Ctrl+C.
func proxyCmd(args []string) error {
	def := config.Default()
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	addr := fs.String("addr", def.ProxyAddr, "address to listen on")
	mode := fs.String("mode", def.Mode, "method: both | tlsrec | tcp | none")
	delay := fs.Duration("delay", time.Duration(def.DelayMs)*time.Millisecond, "pause between split TCP packets")
	doh := fs.String("doh", def.DoH, "DNS-over-HTTPS address; empty = system DNS")
	sysProxy := fs.Bool("sysproxy", false, "set the Windows proxy while running, restore on exit")
	verbose := fs.Bool("v", false, "log every connection")
	fs.Parse(args)

	m, err := proxy.ParseMode(*mode)
	if err != nil {
		return err
	}
	cfg := def
	cfg.DoH = *doh
	p := proxy.New(proxy.Settings{Mode: m, Delay: *delay}, cfg.Resolver())
	p.Verbose = *verbose

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	log.Printf("fdpi %s proxy on %s (method %s, dns %q)", version, ln.Addr(), m, *doh)

	restore := func() {}
	if *sysProxy {
		if r, err := platform.EnableSystemProxy(ln.Addr().String()); err != nil {
			log.Printf("could not set the system proxy: %v", err)
		} else {
			restore = r
			log.Printf("Windows proxy set (restored on exit)")
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		restore()
		ln.Close()
	}()
	err = p.Serve(ln)
	restore()
	return err
}
