//go:build windows

package platform

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	user32                            = sysDLL("user32.dll")
	procMessageBoxW                   = user32.NewProc("MessageBoxW")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")

	kernel32           = sysDLL("kernel32.dll")
	procCreateMutexW   = kernel32.NewProc("CreateMutexW")
	procOpenMutexW     = kernel32.NewProc("OpenMutexW")
	procAttachConsole  = kernel32.NewProc("AttachConsole")
	shell32            = sysDLL("shell32.dll")
	procShellExecuteW  = shell32.NewProc("ShellExecuteW")
	wininet            = sysDLL("wininet.dll")
	procInternetSetOpt = wininet.NewProc("InternetSetOptionW")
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

// ---- system proxy ----------------------------------------------------------

const inetKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// EnableSystemProxy points the current user's Windows proxy setting at addr
// and returns a function that puts the previous setting back.
func EnableSystemProxy(addr string) (restore func(), err error) {
	prevEnable, hadEnable := regDWORD(hkcu, inetKey, "ProxyEnable")
	prevServer, hadServer := regString(hkcu, inetKey, "ProxyServer")
	prevOverride, hadOverride := regString(hkcu, inetKey, "ProxyOverride")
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

	return func() {
		if hadEnable {
			SetUserDWORD(inetKey, "ProxyEnable", prevEnable)
		} else {
			DeleteUserValue(inetKey, "ProxyEnable")
		}
		restoreString("ProxyServer", prevServer, hadServer)
		restoreString("ProxyOverride", prevOverride, hadOverride)
		notifyProxyChange()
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
	if srv, ok := regString(hkcu, inetKey, "ProxyServer"); ok && strings.EqualFold(srv, addr) {
		SetUserDWORD(inetKey, "ProxyEnable", 0)
		notifyProxyChange()
	}
}

// notifyProxyChange tells running apps (Edge, Chrome, ...) to re-read the
// proxy setting right away.
func notifyProxyChange() {
	const (
		optSettingsChanged = 39
		optRefresh         = 37
	)
	procInternetSetOpt.Call(0, optSettingsChanged, 0, 0)
	procInternetSetOpt.Call(0, optRefresh, 0, 0)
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
	if _, ok := regString(hkcu, runKey, name); !ok {
		return false
	}
	typ, data, ok := regGet(hkcu, approvedKey, name)
	if ok && typ == regTypeBinary && len(data) > 0 && data[0]&1 == 1 {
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

const (
	mbOK          = 0x0
	mbYesNoCancel = 0x3
	mbYesNo       = 0x4
	mbIconError   = 0x10
	mbIconQuest   = 0x20
	mbIconWarn    = 0x30
	mbIconInfo    = 0x40
	mbForeground  = 0x10000
	mbTopmost     = 0x40000
)

func messageBox(title, text string, flags uintptr) Answer {
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(u16(text))),
		uintptr(unsafe.Pointer(u16(title))), flags|mbForeground|mbTopmost)
	return Answer(r)
}

func Info(title, text string)  { messageBox(title, text, mbOK|mbIconInfo) }
func Warn(title, text string)  { messageBox(title, text, mbOK|mbIconWarn) }
func Error(title, text string) { messageBox(title, text, mbOK|mbIconError) }

// Ask shows a Yes/No question and reports whether the user chose Yes.
func Ask(title, text string) bool {
	return messageBox(title, text, mbYesNo|mbIconQuest) == AnswerYes
}

// AskYesNoCancel shows a question with Yes, No and Cancel buttons.
func AskYesNoCancel(title, text string) Answer {
	return messageBox(title, text, mbYesNoCancel|mbIconQuest)
}

// ---- opening things --------------------------------------------------------

// ShellOpen opens a file or URL with its default program.
func ShellOpen(target string) error {
	const swShowNormal = 1
	r, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(u16("open"))),
		uintptr(unsafe.Pointer(u16(target))), 0, 0, swShowNormal)
	if r <= 32 { // ShellExecute's documented failure range
		return syscall.Errno(r)
	}
	return nil
}

// OpenAppWindow shows url in a plain app-style window (Edge's app mode),
// falling back to the default browser.
func OpenAppWindow(url string) error {
	if edge := edgePath(); edge != "" {
		if err := exec.Command(edge, "--app="+url).Start(); err == nil {
			return nil
		}
	}
	return ShellOpen(url)
}

func edgePath() string {
	const appPath = `Software\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`
	for _, root := range []syscall.Handle{hkcu, hklm} {
		if p, ok := regString(root, appPath, ""); ok && p != "" {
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

const errAlreadyExists = syscall.Errno(183)

// ClaimSingleInstance takes a named lock for the life of the process. It
// reports false if another process already holds it.
func ClaimSingleInstance(name string) (bool, error) {
	h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16(`Local\`+name))))
	if h == 0 {
		return false, err
	}
	if errors.Is(err, errAlreadyExists) {
		syscall.CloseHandle(syscall.Handle(h))
		return false, nil
	}
	return true, nil // the handle stays open until the process exits
}

// InstanceRunning reports whether some process holds the named lock.
func InstanceRunning(name string) bool {
	const synchronize = 0x00100000
	h, _, _ := procOpenMutexW.Call(synchronize, 0, uintptr(unsafe.Pointer(u16(`Local\`+name))))
	if h == 0 {
		return false
	}
	syscall.CloseHandle(syscall.Handle(h))
	return true
}

// ---- console ---------------------------------------------------------------

// AttachParentConsole lets a windowless build print to the terminal it was
// started from. It does nothing when there is no such terminal.
func AttachParentConsole() {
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
