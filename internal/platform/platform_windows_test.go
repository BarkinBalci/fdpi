//go:build windows

package platform

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

const testKey = `Software\fdpi-test`

func TestRegistryRoundTrip(t *testing.T) {
	defer DeleteUserKey(testKey)
	if err := SetUserString(testKey, "s", "héllo wörld"); err != nil {
		t.Fatal(err)
	}
	if err := SetUserDWORD(testKey, "d", 0xDEADBEEF); err != nil {
		t.Fatal(err)
	}
	if v, ok := UserString(testKey, "s"); !ok || v != "héllo wörld" {
		t.Fatalf("string = %q, %v", v, ok)
	}
	if v, ok := userDWORD(testKey, "d"); !ok || v != 0xDEADBEEF {
		t.Fatalf("dword = %x, %v", v, ok)
	}
	if err := DeleteUserValue(testKey, "s"); err != nil {
		t.Fatal(err)
	}
	if _, ok := UserString(testKey, "s"); ok {
		t.Fatal("value still there after delete")
	}
	if err := DeleteUserValue(testKey, "never-existed"); err != nil {
		t.Fatal("deleting a missing value should be fine:", err)
	}
	DeleteUserValue(testKey, "d")
	if err := DeleteUserKey(testKey); err != nil {
		t.Fatal(err)
	}
}

func TestEnvProxy(t *testing.T) {
	old := envKey
	envKey = testKey + "-env"
	defer func() { DeleteUserKey(envKey); envKey = old }()
	const addr, own = "127.0.0.1:8881", "http://proxy.example:3128"
	check := func(name, want string) {
		t.Helper()
		if v, _ := UserString(envKey, name); v != want {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}

	for range 2 { // the second run finds what a killed one left behind
		if err := setEnvProxy(addr); err != nil {
			t.Fatal(err)
		}
	}
	check("HTTPS_PROXY", "http://"+addr)
	check("NO_PROXY", localAddrs)
	clearEnvProxy(addr)
	check("HTTPS_PROXY", "")
	check("NO_PROXY", "")

	// The user's own values stay.
	SetUserString(envKey, "NO_PROXY", "intranet")
	setEnvProxy(addr)
	clearEnvProxy(addr)
	check("NO_PROXY", "intranet")
	SetUserString(envKey, "HTTPS_PROXY", own)
	setEnvProxy(addr)
	clearEnvProxy(addr)
	check("HTTPS_PROXY", own)
}

func TestCreateShortcut(t *testing.T) {
	lnk := filepath.Join(t.TempDir(), "test.lnk")
	sys, _ := windows.GetSystemDirectory()
	target := filepath.Join(sys, "notepad.exe")
	if err := CreateShortcut(lnk, target, "--x", target, "test"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(lnk)
	if err != nil {
		t.Fatal(err)
	}
	// Shell link files start with a 4-byte header size of 0x4C.
	if !bytes.HasPrefix(b, []byte{0x4C, 0, 0, 0}) {
		t.Fatal("not a shell link file")
	}
}

func TestSingleInstance(t *testing.T) {
	name := "fdpi-test-" + filepath.Base(t.TempDir())
	if InstanceRunning(name) {
		t.Fatal("lock exists before anyone took it")
	}
	first, err := ClaimSingleInstance(name)
	if err != nil || !first {
		t.Fatalf("first claim: %v %v", first, err)
	}
	if !InstanceRunning(name) {
		t.Fatal("lock not visible")
	}
	if again, _ := ClaimSingleInstance(name); again {
		t.Fatal("second claim should fail")
	}
}
