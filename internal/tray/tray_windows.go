//go:build windows

package tray

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/BarkinBalci/fdpi/internal/icon"
	"golang.org/x/sys/windows"
)

var (
	user32                       = sysDLL("user32.dll")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procSetMenuDefaultItem       = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")

	shell32              = sysDLL("shell32.dll")
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")

	kernel32             = sysDLL("kernel32.dll")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

var sysDLL = windows.NewLazySystemDLL

const (
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmEndSession  = 0x0016
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B
	wmNull        = 0x0000
	wmApp         = 0x8000
	wmTrayIcon    = wmApp + 1 // the icon's mouse events
	wmRefresh     = wmApp + 2 // state changed: redraw icon and tooltip

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2

	nifMessage = 0x1
	nifIcon    = 0x2
	nifTip     = 0x4

	mfString    = 0x0
	mfGrayed    = 0x1
	mfSeparator = 0x800

	tpmRightButton = 0x2
	tpmNoNotify    = 0x80
	tpmReturnCmd   = 0x100

	smCxSmIcon = 49
)

const (
	cmdOpen = iota + 1
	cmdPause
	cmdLog
	cmdUpdate
	cmdQuit
)

// notifyIconData is NOTIFYICONDATAW; Go lays it out like C does on 64-bit
// Windows (976 bytes).
type notifyIconData struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        [16]byte
	BalloonIcon     uintptr
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Wnd     uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

// Tray is a running notification-area icon.
type Tray struct {
	cb      Callbacks
	version string
	paused  atomic.Bool
	update  atomic.Value // string: a newer version, once one is found

	hwnd           uintptr
	taskbarCreated uint32
	iconActive     uintptr
	iconPaused     uintptr
	lastOpen       time.Time
	ready          chan struct{}
	readyOnce      sync.Once
	quitOnce       sync.Once
}

var current *Tray // the window procedure needs to find its Tray

// New prepares a tray icon; Run shows it.
func New(version string, paused bool, cb Callbacks) *Tray {
	t := &Tray{cb: cb, version: version, ready: make(chan struct{})}
	t.paused.Store(paused)
	return t
}

// SetPaused switches the icon between active (blue) and paused (grey).
func (t *Tray) SetPaused(p bool) {
	t.paused.Store(p)
	<-t.ready
	procPostMessageW.Call(t.hwnd, wmRefresh, 0, 0)
}

// SetUpdate adds an "Update to <version>" item to the menu.
func (t *Tray) SetUpdate(version string) { t.update.Store(version) }

// Close removes the icon and makes Run return.
func (t *Tray) Close() {
	t.quitOnce.Do(func() {
		<-t.ready
		procPostMessageW.Call(t.hwnd, wmClose, 0, 0)
	})
}

// Run shows the icon and handles its events until Close. It must be called
// once, and it keeps its goroutine on one OS thread, as Windows requires.
func (t *Tray) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Never leave SetPaused or Close waiting, even if the icon fails.
	defer t.readyOnce.Do(func() { close(t.ready) })
	if current != nil {
		return errors.New("tray already running")
	}
	current = t

	inst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("fdpiTrayWindow")
	wc := wndClassEx{
		WndProc:   syscall.NewCallback(wndProc),
		Instance:  inst,
		ClassName: className,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return err
	}
	title, _ := syscall.UTF16PtrFromString("fdpi")
	// A hidden ordinary window, not a message-only one: the menu needs a
	// window that can come to the foreground, or it won't close properly.
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0, 0, 0, inst, 0)
	if hwnd == 0 {
		return err
	}
	t.hwnd = hwnd
	tbc, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbc)))
	t.taskbarCreated = uint32(r)

	size, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	if size == 0 {
		size = 16
	}
	t.iconActive = makeIcon(int(size), false)
	t.iconPaused = makeIcon(int(size), true)
	defer procDestroyIcon.Call(t.iconActive)
	defer procDestroyIcon.Call(t.iconPaused)

	if !t.notify(nimAdd) {
		procDestroyWindow.Call(hwnd)
		return errors.New("could not add the tray icon")
	}
	t.readyOnce.Do(func() { close(t.ready) })

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 { // 0: WM_QUIT, -1: error
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func makeIcon(size int, paused bool) uintptr {
	png := icon.PNG(icon.Tray(size, paused))
	const iconVersion = 0x00030000
	h, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)),
		1, iconVersion, uintptr(size), uintptr(size), 0)
	return h
}

func (t *Tray) notify(action uintptr) bool {
	d := notifyIconData{Wnd: t.hwnd, ID: 1, Flags: nifMessage | nifIcon | nifTip, CallbackMessage: wmTrayIcon}
	d.Size = uint32(unsafe.Sizeof(d))
	d.Icon = t.iconActive
	tip := "fdpi: on"
	if t.paused.Load() {
		d.Icon = t.iconPaused
		tip = "fdpi: paused"
	}
	u, _ := syscall.UTF16FromString(tip)
	copy(d.Tip[:len(d.Tip)-1], u)
	r, _, _ := procShellNotifyIconW.Call(action, uintptr(unsafe.Pointer(&d)))
	return r != 0
}

func (t *Tray) run(f func()) {
	if f != nil {
		go f()
	}
}

func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	t := current
	switch uint32(message) {
	case wmTrayIcon:
		switch uint32(lParam) {
		case wmLButtonUp:
			if time.Since(t.lastOpen) > time.Second { // one window per click burst
				t.lastOpen = time.Now()
				t.run(t.cb.Open)
			}
		case wmRButtonUp, wmContextMenu:
			t.showMenu()
		}
		return 0
	case wmRefresh:
		t.notify(nimModify)
		return 0
	case wmEndSession:
		if wParam != 0 && t.cb.SessionEnding != nil {
			t.cb.SessionEnding()
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		t.notify(nimDelete)
		procPostQuitMessage.Call(0)
		return 0
	}
	if t != nil && uint32(message) == t.taskbarCreated && t.taskbarCreated != 0 {
		t.notify(nimAdd) // Explorer restarted: put the icon back
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
}

func (t *Tray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	add := func(flags, id uintptr, text string) {
		p, _ := syscall.UTF16PtrFromString(text)
		procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
	}
	status, pause := "fdpi: on", "Pause"
	if t.paused.Load() {
		status, pause = "fdpi: paused", "Resume"
	}
	add(mfString|mfGrayed, 0, status)
	add(mfSeparator, 0, "")
	add(mfString, cmdOpen, "Open")
	add(mfString, cmdPause, pause)
	add(mfString, cmdLog, "Log")
	if v, _ := t.update.Load().(string); v != "" {
		add(mfString, cmdUpdate, "Update to "+v+"…")
	}
	add(mfSeparator, 0, "")
	add(mfString, cmdQuit, "Quit")
	procSetMenuDefaultItem.Call(menu, cmdOpen, 0)

	var pt struct{ X, Y int32 }
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.X), uintptr(pt.Y), 0, t.hwnd, 0)
	procPostMessageW.Call(t.hwnd, wmNull, 0, 0)

	switch cmd {
	case cmdOpen:
		t.run(t.cb.Open)
	case cmdPause:
		t.run(t.cb.TogglePause)
	case cmdLog:
		t.run(t.cb.OpenLog)
	case cmdUpdate:
		t.run(t.cb.OpenUpdate)
	case cmdQuit:
		t.run(t.cb.Quit)
	}
}
