//go:build windows

package platform

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Functions x/sys/windows doesn't wrap. NewLazySystemDLL only ever loads
// from System32, so a DLL planted next to fdpi.exe can't be picked up.
var (
	procSetProcessDpiAwarenessContext = windows.NewLazySystemDLL("user32.dll").NewProc("SetProcessDpiAwarenessContext")
	procAttachConsole                 = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	procInternetSetOption             = windows.NewLazySystemDLL("wininet.dll").NewProc("InternetSetOptionW")
	procSendMessageTimeout            = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	procFindWindowEx                  = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowExW")
	procGetWindow                     = windows.NewLazySystemDLL("user32.dll").NewProc("GetWindow")
	procIsIconic                      = windows.NewLazySystemDLL("user32.dll").NewProc("IsIconic")
	procShowWindow                    = windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow")
	procSetForegroundWindow           = windows.NewLazySystemDLL("user32.dll").NewProc("SetForegroundWindow")
)

// Init prepares the process: sharp (not blurry) dialogs and tray icons on
// high-DPI screens.
func Init() {
	if procSetProcessDpiAwarenessContext.Find() == nil {
		const systemAware = ^uintptr(1) // DPI_AWARENESS_CONTEXT_SYSTEM_AWARE (-2)
		procSetProcessDpiAwarenessContext.Call(systemAware)
	}
}

// DataDir is where fdpi keeps its exe, settings and log.
func DataDir() (string, error) {
	if d, ok := dataDirOverride(); ok {
		return d, nil
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("LOCALAPPDATA is not set")
	}
	return filepath.Join(base, "fdpi"), nil
}

func u16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil { // only if s contains NUL
		p, _ = windows.UTF16PtrFromString("")
	}
	return p
}

// ---- system proxy ----------------------------------------------------------

const inetKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// EnableSystemProxy points the current user's Windows proxy setting at addr
// and returns a function that puts the previous setting back.
func EnableSystemProxy(addr string) (restore func(), err error) {
	prevEnable, hadEnable := userDWORD(inetKey, "ProxyEnable")
	prevServer, hadServer := UserString(inetKey, "ProxyServer")
	prevOverride, hadOverride := UserString(inetKey, "ProxyOverride")
	if strings.EqualFold(prevServer, addr) {
		// Left over from a run that was stopped hard (power loss, Task
		// Manager). Don't "restore" our own setting later: switch it off.
		prevEnable, hadEnable = 0, true
	}

	if err := SetUserString(inetKey, "ProxyServer", addr); err != nil {
		return nil, err
	}
	if err := SetUserString(inetKey, "ProxyOverride", "<local>"); err != nil {
		return nil, err
	}
	if err := SetUserDWORD(inetKey, "ProxyEnable", 1); err != nil {
		return nil, err
	}
	notifyProxyChange()
	if err := setEnvProxy(addr); err != nil {
		log.Printf("could not set HTTPS_PROXY: %v", err)
	}

	return func() {
		if hadEnable {
			SetUserDWORD(inetKey, "ProxyEnable", prevEnable)
		} else {
			DeleteUserValue(inetKey, "ProxyEnable")
		}
		restoreString("ProxyServer", prevServer, hadServer)
		restoreString("ProxyOverride", prevOverride, hadOverride)
		notifyProxyChange()
		clearEnvProxy(addr)
	}, nil
}

func restoreString(name, val string, had bool) {
	if had {
		SetUserString(inetKey, name, val)
	} else {
		DeleteUserValue(inetKey, name)
	}
}

// DisableSystemProxyIfOurs switches the Windows proxy off if it still points
// at addr, e.g. after fdpi was killed before it could clean up.
func DisableSystemProxyIfOurs(addr string) {
	if srv, ok := UserString(inetKey, "ProxyServer"); ok && strings.EqualFold(srv, addr) {
		SetUserDWORD(inetKey, "ProxyEnable", 0)
		notifyProxyChange()
	}
	clearEnvProxy(addr)
}

// notifyProxyChange tells running apps (Edge, Chrome, ...) to re-read the
// proxy setting right away.
func notifyProxyChange() {
	const (
		optSettingsChanged = 39
		optRefresh         = 37
	)
	procInternetSetOption.Call(0, optSettingsChanged, 0, 0)
	procInternetSetOption.Call(0, optRefresh, 0, 0)
}

// Some apps, Roblox among them, ignore the Windows proxy setting but read
// HTTPS_PROXY when they start.

// envKey can't be "Volatile Environment", which would clear itself at
// sign-out: Explorer doesn't pass changes there on to the apps it starts.
var envKey = `Environment` // tests use another key

const localAddrs = "localhost,127.0.0.1,::1,.local,.lan,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"

// setEnvProxy points HTTPS_PROXY at addr, unless the user has set their own.
func setEnvProxy(addr string) error {
	if v, ok := UserString(envKey, "HTTPS_PROXY"); ok && v != "http://"+addr {
		return nil
	}
	if err := SetUserString(envKey, "HTTPS_PROXY", "http://"+addr); err != nil {
		return err
	}
	if _, ok := UserString(envKey, "NO_PROXY"); !ok {
		SetUserString(envKey, "NO_PROXY", localAddrs)
	}
	notifyEnvChange()
	return nil
}

func clearEnvProxy(addr string) {
	if v, _ := UserString(envKey, "HTTPS_PROXY"); v != "http://"+addr {
		return
	}
	DeleteUserValue(envKey, "HTTPS_PROXY")
	if v, _ := UserString(envKey, "NO_PROXY"); v == localAddrs {
		DeleteUserValue(envKey, "NO_PROXY")
	}
	notifyEnvChange()
}

// notifyEnvChange makes Explorer re-read the environment it gives new apps.
func notifyEnvChange() {
	const (
		hwndBroadcast   = 0xFFFF
		wmSettingChange = 0x001A
		abortIfHung     = 0x0002
		timeoutMs       = 1000
	)
	procSendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0,
		uintptr(unsafe.Pointer(u16("Environment"))), abortIfHung, timeoutMs, 0)
}

// ---- start at sign-in ------------------------------------------------------

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

// SetAutostart makes cmdline run at sign-in under the given name. It also
// clears a "disabled" mark the user may have set in Task Manager.
func SetAutostart(name, cmdline string) error {
	if err := SetUserString(runKey, name, cmdline); err != nil {
		return err
	}
	return DeleteUserValue(approvedKey, name)
}

func RemoveAutostart(name string) error {
	DeleteUserValue(approvedKey, name)
	return DeleteUserValue(runKey, name)
}

// AutostartEnabled reports whether name will start at sign-in: it is
// registered and not disabled in Task Manager's Startup apps.
func AutostartEnabled(name string) bool {
	if _, ok := UserString(runKey, name); !ok {
		return false
	}
	if data, ok := userBinary(approvedKey, name); ok && len(data) > 0 && data[0]&1 == 1 {
		return false
	}
	return true
}

// ---- dialogs ---------------------------------------------------------------

type Answer int

const (
	AnswerOK     Answer = 1
	AnswerCancel Answer = 2
	AnswerYes    Answer = 6
	AnswerNo     Answer = 7
)

func messageBox(title, text string, flags uint32) Answer {
	r, _ := windows.MessageBox(0, u16(text), u16(title), flags|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
	return Answer(r)
}

func Info(title, text string)  { messageBox(title, text, windows.MB_OK|windows.MB_ICONINFORMATION) }
func Warn(title, text string)  { messageBox(title, text, windows.MB_OK|windows.MB_ICONWARNING) }
func Error(title, text string) { messageBox(title, text, windows.MB_OK|windows.MB_ICONERROR) }

// Ask shows a Yes/No question and reports whether the user chose Yes.
func Ask(title, text string) bool {
	return messageBox(title, text, windows.MB_YESNO|windows.MB_ICONQUESTION) == AnswerYes
}

// AskYesNoCancel shows a question with Yes, No and Cancel buttons.
func AskYesNoCancel(title, text string) Answer {
	return messageBox(title, text, windows.MB_YESNOCANCEL|windows.MB_ICONQUESTION)
}

// ---- opening things --------------------------------------------------------

// ShellOpen opens a file or URL with its default program.
func ShellOpen(target string) error {
	return windows.ShellExecute(0, u16("open"), u16(target), nil, nil, windows.SW_SHOWNORMAL)
}

// OpenAppWindow shows url in a plain app-style window (Edge's app mode),
// falling back to the default browser. If that window is already open, it
// brings it to the front instead of opening another.
//
// The window gets an Edge profile of its own inside fdpi's folder: it opens
// at fdpi's size instead of whatever size the user's Edge remembers, and
// the window's history and cookies stay out of their normal browsing.
func OpenAppWindow(url string) error {
	if edge := edgePath(); edge != "" {
		args := []string{"--app=" + url, "--window-size=480,800", "--no-first-run", "--no-default-browser-check"}
		if dir, err := DataDir(); err == nil {
			profile := filepath.Join(dir, "window")
			if focusAppWindow(profile) {
				return nil
			}
			args = append(args, "--user-data-dir="+profile)
		}
		if err := exec.Command(edge, args...).Start(); err == nil {
			return nil
		}
	}
	return ShellOpen(url)
}

// focusAppWindow brings the window of the Edge running on profile to the
// front, restoring it if minimized, and reports whether there was one.
func focusAppWindow(profile string) bool {
	// Chromium's single-instance lock: a message-only window, titled with
	// the profile's path, in the browser process that owns the profile.
	const hwndMessage = ^uintptr(2) // HWND_MESSAGE (-3)
	lock, _, _ := procFindWindowEx.Call(hwndMessage, 0,
		uintptr(unsafe.Pointer(u16("Chrome_MessageWindow"))), uintptr(unsafe.Pointer(u16(profile))))
	if lock == 0 {
		return false
	}
	var browser uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(lock), &browser); err != nil {
		return false
	}

	const (
		gwOwner   = 4
		swRestore = 9
	)
	class := uintptr(unsafe.Pointer(u16("Chrome_WidgetWin_1")))
	for w := uintptr(0); ; {
		if w, _, _ = procFindWindowEx.Call(0, w, class, 0); w == 0 {
			// Edge keeps running for a while after its last window closes.
			return false
		}
		var pid uint32
		windows.GetWindowThreadProcessId(windows.HWND(w), &pid)
		if pid != browser || !windows.IsWindowVisible(windows.HWND(w)) {
			continue
		}
		if owner, _, _ := procGetWindow.Call(w, gwOwner); owner != 0 { // menus and popups
			continue
		}
		if minimized, _, _ := procIsIconic.Call(w); minimized != 0 {
			procShowWindow.Call(w, swRestore)
		}
		procSetForegroundWindow.Call(w)
		return true
	}
}

func edgePath() string {
	const appPath = `Software\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		if p, ok := readString(root, appPath, ""); ok && p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		p := filepath.Join(os.Getenv(env), `Microsoft\Edge\Application\msedge.exe`)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// ---- single instance -------------------------------------------------------

// ClaimSingleInstance takes a named lock for the life of the process. It
// reports false if another process already holds it.
func ClaimSingleInstance(name string) (bool, error) {
	h, err := windows.CreateMutex(nil, false, u16(`Local\`+name))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(h)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil // the handle stays open until the process exits
}

// InstanceRunning reports whether some process holds the named lock.
func InstanceRunning(name string) bool {
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, u16(`Local\`+name))
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

// ---- console ---------------------------------------------------------------

// AttachParentConsole lets a windowless build print to the terminal it was
// started from. It does nothing when there is no such terminal.
func AttachParentConsole() {
	// Output already redirected to a file or pipe: leave it there.
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	const attachParent = ^uintptr(0) // ATTACH_PARENT_PROCESS (-1)
	if r, _, _ := procAttachConsole.Call(attachParent); r == 0 {
		return
	}
	f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	os.Stdout, os.Stderr = f, f
	log.SetOutput(f)
	f.WriteString("\r\n") // the shell already printed its prompt
}
