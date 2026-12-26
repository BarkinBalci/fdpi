//go:build windows

package install

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/BarkinBalci/fdpi/internal/config"
	"github.com/BarkinBalci/fdpi/internal/icon"
	"github.com/BarkinBalci/fdpi/internal/platform"
	"github.com/BarkinBalci/fdpi/internal/ui"
)

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\fdpi`

// Installed reports the installed version, if fdpi is installed.
func Installed() (version string, ok bool) {
	p, err := GetPaths()
	if err != nil {
		return "", false
	}
	if _, err := os.Stat(p.Exe); err != nil {
		return "", false
	}
	v, _ := platform.UserString(uninstallKey, "DisplayVersion")
	return v, true
}

// Install copies this exe into place, registers it with Windows and starts
// it. An existing install is stopped and replaced; its settings are kept.
func Install(version string) error {
	p, err := GetPaths()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return err
	}
	StopRunning()

	self, err := os.Executable()
	if err != nil {
		return err
	}
	if !samePath(self, p.Exe) {
		if err := copyWithRetry(self, p.Exe); err != nil {
			return fmt.Errorf("copy fdpi.exe: %w", err)
		}
	}
	if err := makeWindowless(p.Exe); err != nil {
		return fmt.Errorf("prepare fdpi.exe: %w", err)
	}
	if err := os.WriteFile(p.Icon, icon.ICO(), 0o644); err != nil {
		return err
	}

	cfg, err := config.Load(p.Config)
	if err != nil { // unreadable settings: start over rather than fail
		cfg = config.Default()
		cfg.Token = config.NewToken()
	}
	if err := config.Save(p.Config, cfg); err != nil {
		return err
	}

	if err := platform.SetAutostart(AppName, AutostartCommand(p)); err != nil {
		return fmt.Errorf("start at sign-in: %w", err)
	}
	if err := registerUninstall(p, version); err != nil {
		return fmt.Errorf("Installed apps entry: %w", err)
	}
	// The Start menu shortcut is a convenience; don't fail the install over it.
	platform.CreateShortcut(shortcutPath(), p.Exe, "", p.Icon, "Get around internet blocking")

	return platform.StartDetached(p.Exe, "run", "--open")
}

func shortcutPath() string {
	return filepath.Join(platform.StartMenuDir(), "fdpi.lnk")
}

func registerUninstall(p Paths, version string) error {
	exe := quoteArg(p.Exe)
	var sizeKB uint32
	if st, err := os.Stat(p.Exe); err == nil {
		sizeKB = uint32(st.Size() / 1024)
	}
	for name, v := range map[string]string{
		"DisplayName":          "fdpi",
		"DisplayVersion":       version,
		"Publisher":            "fdpi",
		"DisplayIcon":          p.Icon,
		"InstallLocation":      p.Dir,
		"UninstallString":      exe + " uninstall",
		"QuietUninstallString": exe + " uninstall --quiet",
		"URLInfoAbout":         ProjectURL,
		"HelpLink":             ProjectURL,
		"InstallDate":          time.Now().Format("20060102"),
	} {
		if err := platform.SetUserString(uninstallKey, name, v); err != nil {
			return err
		}
	}
	for name, v := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": sizeKB} {
		if err := platform.SetUserDWORD(uninstallKey, name, v); err != nil {
			return err
		}
	}
	return nil
}

// StopRunning asks a running fdpi to quit cleanly (so it can restore the
// proxy setting), and force-stops it if it doesn't.
func StopRunning() {
	p, err := GetPaths()
	if err != nil {
		return
	}
	cfg, cfgErr := config.Load(p.Config)
	if platform.InstanceRunning(InstanceName()) && cfgErr == nil {
		ui.RequestQuit(cfg.UIAddr, cfg.Token)
		for i := 0; i < 50 && platform.InstanceRunning(InstanceName()); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if platform.TerminateProcessesAt(p.Exe) > 0 && cfgErr == nil {
		// It couldn't clean up after itself.
		platform.DisableSystemProxyIfOurs(cfg.ProxyAddr)
		platform.DisableAppProxy()
	}
}

// Uninstall removes everything Install added. It must not run from the
// installed exe itself (see UninstallFromTemp), since that file is deleted.
func Uninstall() error {
	p, err := GetPaths()
	if err != nil {
		return err
	}
	StopRunning()
	if cfg, err := config.Load(p.Config); err == nil {
		platform.DisableSystemProxyIfOurs(cfg.ProxyAddr)
	}
	platform.DisableAppProxy()
	platform.RemoveAutostart(AppName)
	platform.DeleteUserKey(uninstallKey)
	os.Remove(shortcutPath())

	for range 20 { // files may stay locked for a moment after the app exits
		if os.RemoveAll(p.Dir) == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	// Still locked, most likely by the fdpi window closing: finish later.
	return platform.RemoveDirLater(p.Dir)
}

// UninstallFromTemp copies this exe to the temp folder and runs the
// uninstall from there, so the installed copy can be deleted. The temp copy
// deletes itself afterwards.
func UninstallFromTemp(quiet bool) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "fdpi-uninstall-*.exe")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Close()
	if err := copyFile(self, tmp); err != nil {
		return err
	}
	args := []string{"uninstall", "--from-temp"}
	if quiet {
		args = append(args, "--quiet")
	}
	return platform.StartDetached(tmp, args...)
}

func copyWithRetry(src, dst string) error {
	var err error
	for range 20 {
		if err = copyFile(src, dst); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// makeWindowless sets the exe's PE "subsystem" field to GUI, so Windows
// starts it without a console window. Release builds already are; this
// covers copies made from a development build.
func makeWindowless(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) < 0x40 || b[0] != 'M' || b[1] != 'Z' {
		return errors.New("not an exe")
	}
	peOff := int(binary.LittleEndian.Uint32(b[0x3C:]))
	sub := peOff + 4 + 20 + 68 // PE signature + COFF header + offset of Subsystem
	if sub+2 > len(b) || !bytes.Equal(b[peOff:peOff+4], []byte("PE\x00\x00")) {
		return errors.New("bad PE header")
	}
	if binary.LittleEndian.Uint16(b[sub:]) == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		return nil
	}
	binary.LittleEndian.PutUint16(b[sub:], pe.IMAGE_SUBSYSTEM_WINDOWS_GUI)
	return os.WriteFile(path, b, 0o755)
}
