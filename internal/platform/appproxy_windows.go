//go:build windows

package platform

import (
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Some programs, Roblox among them, bring their own HTTP library. It never
// looks at the Windows proxy setting, but does read HTTPS_PROXY from the
// environment, so fdpi puts its address there too.

// Not "Volatile Environment", which would clean itself up at sign-out:
// Explorer doesn't pass changes there on to the programs it starts.
var userEnvKey = `Environment` // changed by tests

const (
	machineEnvKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`

	proxyVar    = "HTTPS_PROXY"
	allProxyVar = "ALL_PROXY"
	noProxyVar  = "NO_PROXY"
	// markVar repeats the value fdpi gave HTTPS_PROXY, so fdpi only ever
	// removes its own.
	markVar = "FDPI_HTTPS_PROXY"

	noProxyValue = "localhost,127.0.0.1,::1,.local,.lan,.internal,.home.arpa," +
		"10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,169.254.0.0/16"
)

// ErrOwnProxy means the user already has a proxy in their environment.
var ErrOwnProxy = errors.New("another proxy is already set in the environment")

// EnableAppProxy points programs started from now on at addr, unless the
// user has set a proxy of their own.
func EnableAppProxy(addr string) error {
	removeAppProxy() // left over from a run that was stopped hard
	for _, name := range []string{proxyVar, allProxyVar} {
		if v, ok := UserString(userEnvKey, name); ok && v != "" {
			return ErrOwnProxy
		}
		if v, ok := readString(registry.LOCAL_MACHINE, machineEnvKey, name); ok && v != "" {
			return ErrOwnProxy
		}
	}
	url := "http://" + addr
	// The mark goes first: stopped halfway, fdpi can still tell what's its own.
	if err := SetUserString(userEnvKey, markVar, url); err != nil {
		return err
	}
	if err := SetUserString(userEnvKey, proxyVar, url); err != nil {
		removeAppProxy()
		return err
	}
	if _, ok := UserString(userEnvKey, noProxyVar); !ok {
		SetUserString(userEnvKey, noProxyVar, noProxyValue)
	}
	notifyEnvironmentChange()
	return nil
}

// DisableAppProxy undoes EnableAppProxy and ClaimAppLinks, also after a run
// that was killed before it could.
func DisableAppProxy() {
	releaseAppLinks()
	if removeAppProxy() {
		notifyEnvironmentChange()
	}
}

// AppProxy is the proxy EnableAppProxy set, or "" when it's off.
func AppProxy() string {
	mark, ok := UserString(userEnvKey, markVar)
	if !ok {
		return ""
	}
	if v, _ := UserString(userEnvKey, proxyVar); v != mark {
		return ""
	}
	return mark
}

func removeAppProxy() (removed bool) {
	mark, ok := UserString(userEnvKey, markVar)
	if !ok {
		return false
	}
	if v, ok := UserString(userEnvKey, proxyVar); ok && v == mark {
		DeleteUserValue(userEnvKey, proxyVar)
	}
	if v, ok := UserString(userEnvKey, noProxyVar); ok && v == noProxyValue {
		DeleteUserValue(userEnvKey, noProxyVar)
	}
	DeleteUserValue(userEnvKey, markVar)
	return true
}

// notifyEnvironmentChange makes Explorer re-read the environment it gives
// to the programs it starts. Programs already running keep their old one.
func notifyEnvironmentChange() {
	const (
		hwndBroadcast   = 0xFFFF
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
		timeoutMs       = 1000
	)
	procSendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0,
		uintptr(unsafe.Pointer(u16("Environment"))), smtoAbortIfHung, timeoutMs, 0)
}

// linkEnv is env as a program opened from a link should get it: with proxy
// set, or without fdpi's settings when proxy is "". A proxy of the user's
// own stays.
func linkEnv(env []string, proxy string) []string {
	get := func(env []string, name string) string {
		for _, kv := range env {
			if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, name) {
				return v
			}
		}
		return ""
	}
	mark := get(env, markVar)
	out := make([]string, 0, len(env)+3)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		ours := strings.EqualFold(k, markVar) ||
			mark != "" && strings.EqualFold(k, proxyVar) && v == mark ||
			mark != "" && strings.EqualFold(k, noProxyVar) && v == noProxyValue
		if !ours {
			out = append(out, kv)
		}
	}
	if proxy == "" || get(out, proxyVar) != "" || get(out, allProxyVar) != "" {
		return out
	}
	out = append(out, proxyVar+"="+proxy, markVar+"="+proxy)
	if get(out, noProxyVar) == "" {
		out = append(out, noProxyVar+"="+noProxyValue)
	}
	return out
}

var (
	procSendMessageTimeout       = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	procAllowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")
)
