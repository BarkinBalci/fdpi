//go:build windows

package platform

import (
	"errors"
	"path/filepath"
	"syscall"
	"unsafe"
)

// sysDLL loads a DLL from the Windows system folder by full path, so a DLL
// planted next to fdpi.exe can never be loaded instead.
func sysDLL(name string) *syscall.LazyDLL {
	return syscall.NewLazyDLL(filepath.Join(systemDir, name))
}

var systemDir = func() string {
	buf := make([]uint16, 260)
	k32 := syscall.NewLazyDLL("kernel32.dll") // a KnownDLL: always from System32
	n, _, _ := k32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return `C:\Windows\System32`
	}
	return syscall.UTF16ToString(buf[:n])
}()

var (
	advapi32            = sysDLL("advapi32.dll")
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW = advapi32.NewProc("RegDeleteValueW")
	procRegDeleteKeyW   = advapi32.NewProc("RegDeleteKeyW")
)

const (
	hkcu = syscall.Handle(syscall.HKEY_CURRENT_USER)
	hklm = syscall.Handle(syscall.HKEY_LOCAL_MACHINE)

	regTypeSZ     = 1
	regTypeBinary = 3
	regTypeDWORD  = 4

	errFileNotFound = syscall.Errno(2)
)

func u16(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil { // only if s contains NUL
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func regGet(root syscall.Handle, path, name string) (typ uint32, data []byte, ok bool) {
	var h syscall.Handle
	if syscall.RegOpenKeyEx(root, u16(path), 0, syscall.KEY_READ, &h) != nil {
		return 0, nil, false
	}
	defer syscall.RegCloseKey(h)
	var n uint32
	if syscall.RegQueryValueEx(h, u16(name), nil, &typ, nil, &n) != nil {
		return 0, nil, false
	}
	data = make([]byte, n)
	if n > 0 && syscall.RegQueryValueEx(h, u16(name), nil, &typ, &data[0], &n) != nil {
		return 0, nil, false
	}
	return typ, data[:n], true
}

func regString(root syscall.Handle, path, name string) (string, bool) {
	typ, data, ok := regGet(root, path, name)
	if !ok || (typ != regTypeSZ && typ != syscall.REG_EXPAND_SZ) || len(data) < 2 {
		return "", ok && len(data) < 2
	}
	u := unsafe.Slice((*uint16)(unsafe.Pointer(&data[0])), len(data)/2)
	return syscall.UTF16ToString(u), true
}

func regDWORD(root syscall.Handle, path, name string) (uint32, bool) {
	typ, data, ok := regGet(root, path, name)
	if !ok || typ != regTypeDWORD || len(data) < 4 {
		return 0, false
	}
	return uint32(data[0]) | uint32(data[1])<<8 | uint32(data[2])<<16 | uint32(data[3])<<24, true
}

func regCreate(path string) (syscall.Handle, error) {
	var h syscall.Handle
	r, _, _ := procRegCreateKeyExW.Call(uintptr(hkcu), uintptr(unsafe.Pointer(u16(path))), 0, 0, 0,
		syscall.KEY_READ|syscall.KEY_WRITE, 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return h, nil
}

func regSet(path, name string, typ uint32, data []byte) error {
	h, err := regCreate(path)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)
	var p *byte
	if len(data) > 0 {
		p = &data[0]
	}
	r, _, _ := procRegSetValueExW.Call(uintptr(h), uintptr(unsafe.Pointer(u16(name))), 0,
		uintptr(typ), uintptr(unsafe.Pointer(p)), uintptr(len(data)))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

// The exported helpers below work on HKEY_CURRENT_USER, the only part of
// the registry fdpi ever changes.

func SetUserString(path, name, value string) error {
	u, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(u)*2)
	return regSet(path, name, regTypeSZ, b)
}

func SetUserDWORD(path, name string, v uint32) error {
	return regSet(path, name, regTypeDWORD, []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
}

func UserString(path, name string) (string, bool) { return regString(hkcu, path, name) }

func DeleteUserValue(path, name string) error {
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(hkcu, u16(path), 0, syscall.KEY_WRITE, &h); err != nil {
		if errors.Is(err, errFileNotFound) {
			return nil
		}
		return err
	}
	defer syscall.RegCloseKey(h)
	r, _, _ := procRegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(u16(name))))
	if r != 0 && syscall.Errno(r) != errFileNotFound {
		return syscall.Errno(r)
	}
	return nil
}

// DeleteUserKey removes a key that has no subkeys.
func DeleteUserKey(path string) error {
	r, _, _ := procRegDeleteKeyW.Call(uintptr(hkcu), uintptr(unsafe.Pointer(u16(path))))
	if r != 0 && syscall.Errno(r) != errFileNotFound {
		return syscall.Errno(r)
	}
	return nil
}

// SysDLL is sysDLL for other packages.
func SysDLL(name string) *syscall.LazyDLL { return sysDLL(name) }
