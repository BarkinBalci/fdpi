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

	"golang.org/x/sys/windows"
)

// TerminateProcessesAt force-stops every process running the exe at path
// (other than this one) and returns how many it stopped. It is the fallback
// when asking fdpi to quit nicely didn't work.
func TerminateProcessesAt(path string) int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	n := 0
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if int(e.ProcessID) == os.Getpid() ||
			!strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(path)) {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, e.ProcessID)
		if err != nil {
			continue
		}
		if strings.EqualFold(imagePath(h), path) && windows.TerminateProcess(h, 1) == nil {
			windows.WaitForSingleObject(h, 3000)
			n++
		}
		windows.CloseHandle(h)
	}
	return n
}

func imagePath(h windows.Handle) string {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// StartDetached starts exe with args as an independent process that keeps
// running after this one exits, without a console window.
func StartDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// DeleteAfterExit removes path a few seconds after this process ends. A
// running exe can't delete itself, so this hands the job to cmd.exe.
func DeleteAfterExit(path string) error {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(sys, "cmd.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
		// Raw command line: cmd.exe doesn't follow Go's argument quoting.
		CmdLine: `/d /c ping -n 4 127.0.0.1 >nul & del /f /q "` + path + `"`,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// RemoveDirLater keeps trying to delete dir for about a minute after this
// process ends, for files another program still has open (such as the fdpi
// window's Edge profile while that window closes).
func RemoveDirLater(dir string) error {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(sys, "cmd.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.DETACHED_PROCESS,
		CmdLine: `/d /c for /l %i in (1,1,30) do @(ping -n 3 127.0.0.1 >nul & rmdir /s /q "` + dir +
			`" 2>nul & if not exist "` + dir + `" exit /b)`,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// ---- shortcuts (COM IShellLinkW) -------------------------------------------

var procCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

var (
	clsidShellLink  = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIShellLinkW  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIPersistFile = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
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
	// S_FALSE means COM was already set up on this thread: fine.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return err
	}
	defer windows.CoUninitialize()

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
		return windows.Errno(r)
	}
	return nil
}

// StartMenuDir is the current user's Start menu Programs folder.
func StartMenuDir() string {
	if d, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0); err == nil {
		return d
	}
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`)
}
