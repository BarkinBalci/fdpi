//go:build windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")

	ole32                = sysDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
)

// TerminateProcessesAt force-stops every process running the exe at path
// (other than this one) and returns how many it stopped. It is the fallback
// when asking fdpi to quit nicely didn't work.
func TerminateProcessesAt(path string) int {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer syscall.CloseHandle(snap)
	const (
		processTerminate = 0x0001
		queryLimitedInfo = 0x1000
		synchronize      = 0x00100000
		waitMilliseconds = 3000
	)
	n := 0
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		if int(e.ProcessID) == os.Getpid() ||
			!strings.EqualFold(syscall.UTF16ToString(e.ExeFile[:]), filepath.Base(path)) {
			continue
		}
		h, err := syscall.OpenProcess(processTerminate|queryLimitedInfo|synchronize, false, e.ProcessID)
		if err != nil {
			continue
		}
		if strings.EqualFold(imagePath(h), path) && syscall.TerminateProcess(h, 1) == nil {
			syscall.WaitForSingleObject(h, waitMilliseconds)
			n++
		}
		syscall.CloseHandle(h)
	}
	return n
}

func imagePath(h syscall.Handle) string {
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageNameW.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

// StartDetached starts exe with args as an independent process that keeps
// running after this one exits, without a console window.
func StartDetached(exe string, args ...string) error {
	const (
		detachedProcess       = 0x00000008
		createNewProcessGroup = 0x00000200
		createNoWindow        = 0x08000000
	)
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// DeleteAfterExit removes path a few seconds after this process ends. A
// running exe can't delete itself, so this hands the job to cmd.exe.
func DeleteAfterExit(path string) error {
	const createNoWindow = 0x08000000
	cmd := exec.Command(filepath.Join(systemDir, "cmd.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
		// Raw command line: cmd.exe doesn't follow Go's argument quoting.
		CmdLine: `/d /c ping -n 4 127.0.0.1 >nul & del /f /q "` + path + `"`,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// ---- shortcuts (COM IShellLinkW) -------------------------------------------

type guid struct {
	d1     uint32
	d2, d3 uint16
	d4     [8]byte
}

var (
	clsidShellLink  = guid{0x00021401, 0, 0, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIShellLinkW  = guid{0x000214F9, 0, 0, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIPersistFile = guid{0x0000010B, 0, 0, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// vtable slots used below
const (
	slotQueryInterface  = 0
	slotRelease         = 2
	slotSetDescription  = 7
	slotSetArguments    = 11
	slotSetIconLocation = 17
	slotSetPath         = 20
	slotPersistSave     = 6
)

func comCall(obj unsafe.Pointer, slot int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, slot*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

// CreateShortcut writes a .lnk file at lnkPath that starts target.
func CreateShortcut(lnkPath, target, args, iconPath, description string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const coinitApartmentThreaded = 0x2
	if r, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded); int32(r) < 0 {
		return syscall.Errno(r)
	}
	defer procCoUninitialize.Call()

	var link unsafe.Pointer
	const clsctxInprocServer = 0x1
	if r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)), uintptr(unsafe.Pointer(&link))); int32(r) < 0 || link == nil {
		return errors.New("could not create shell link object")
	}
	defer comCall(link, slotRelease)

	str := func(s string) uintptr { return uintptr(unsafe.Pointer(u16(s))) }
	comCall(link, slotSetPath, str(target))
	comCall(link, slotSetArguments, str(args))
	comCall(link, slotSetDescription, str(description))
	comCall(link, slotSetIconLocation, str(iconPath), 0)

	var file unsafe.Pointer
	if r := comCall(link, slotQueryInterface, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&file))); int32(r) < 0 || file == nil {
		return errors.New("could not get IPersistFile")
	}
	defer comCall(file, slotRelease)
	if r := comCall(file, slotPersistSave, str(lnkPath), 1); int32(r) < 0 {
		return syscall.Errno(r)
	}
	return nil
}

// StartMenuDir is the current user's Start menu Programs folder.
func StartMenuDir() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`)
}
