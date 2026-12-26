//go:build windows

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

const testProxy = "http://127.0.0.1:8881"

// useTestEnvKey keeps a test away from the real user environment.
func useTestEnvKey(t *testing.T) {
	old := userEnvKey
	userEnvKey = testKey + `-env`
	t.Cleanup(func() {
		registry.DeleteKey(registry.CURRENT_USER, userEnvKey)
		userEnvKey = old
	})
}

func TestAppProxy(t *testing.T) {
	useTestEnvKey(t)
	for range 2 { // the second run finds the first one's leftovers
		if err := EnableAppProxy("127.0.0.1:8881"); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := UserString(userEnvKey, "HTTPS_PROXY"); v != testProxy || AppProxy() != testProxy {
		t.Fatalf("HTTPS_PROXY = %q, AppProxy = %q", v, AppProxy())
	}
	if v, _ := UserString(userEnvKey, "NO_PROXY"); !strings.Contains(v, "localhost") {
		t.Fatalf("NO_PROXY = %q", v)
	}
	DisableAppProxy()
	for _, name := range []string{proxyVar, noProxyVar, markVar} {
		if v, ok := UserString(userEnvKey, name); ok {
			t.Errorf("%s = %q after disabling", name, v)
		}
	}
	if AppProxy() != "" {
		t.Error("AppProxy still set")
	}
}

func TestAppProxyKeepsUsersOwn(t *testing.T) {
	useTestEnvKey(t)
	const own = "http://proxy.example:3128"
	for _, name := range []string{"https_proxy", "ALL_PROXY"} {
		SetUserString(userEnvKey, name, own)
		if err := EnableAppProxy("127.0.0.1:8881"); !errors.Is(err, ErrOwnProxy) {
			t.Errorf("%s: err = %v", name, err)
		}
		DisableAppProxy()
		if v, _ := UserString(userEnvKey, name); v != own {
			t.Errorf("%s = %q, want it left alone", name, v)
		}
		DeleteUserValue(userEnvKey, name)
	}

	// Values the user changes while fdpi is on are theirs from then on.
	SetUserString(userEnvKey, noProxyVar, "intranet")
	if err := EnableAppProxy("127.0.0.1:8881"); err != nil {
		t.Fatal(err)
	}
	SetUserString(userEnvKey, proxyVar, own)
	if AppProxy() != "" {
		t.Error("someone else's proxy reported as fdpi's")
	}
	DisableAppProxy()
	if v, _ := UserString(userEnvKey, proxyVar); v != own {
		t.Errorf("HTTPS_PROXY = %q", v)
	}
	if v, _ := UserString(userEnvKey, noProxyVar); v != "intranet" {
		t.Errorf("NO_PROXY = %q", v)
	}
}

func TestLinkEnv(t *testing.T) {
	base := []string{`=C:=C:\`, "Path=x"}
	on := linkEnv(base, testProxy)
	want := append(slices.Clone(base), "HTTPS_PROXY="+testProxy, "FDPI_HTTPS_PROXY="+testProxy, "NO_PROXY="+noProxyValue)
	if !slices.Equal(on, want) {
		t.Errorf("on: %q", on)
	}
	// From a browser started while fdpi was on.
	if got := linkEnv(on, ""); !slices.Equal(got, base) {
		t.Errorf("off: %q", got)
	}
	if got := linkEnv(on, "http://127.0.0.1:9"); !slices.Contains(got, "HTTPS_PROXY=http://127.0.0.1:9") || len(got) != len(on) {
		t.Errorf("moved: %q", got)
	}
	for _, own := range []string{"https_proxy=http://mine:1", "ALL_PROXY=socks5://mine:1"} {
		if got := linkEnv([]string{own}, testProxy); !slices.Equal(got, []string{own}) {
			t.Errorf("own proxy: %q", got)
		}
	}
}

func TestCleanLink(t *testing.T) {
	const s = "roblox-player"
	for in, want := range map[string]string{
		"roblox-player:1+launchmode:play+gameinfo:a_B-c+placelauncherurl:https%3A%2F%2Fx": "roblox-player:1+launchmode:play+gameinfo:a_B-c+placelauncherurl:https%3A%2F%2Fx",
		"ROBLOX-PLAYER:x":              "ROBLOX-PLAYER:x",
		`roblox-player:x" --evil "y\`:  `roblox-player:x%22%20--evil%20%22y%5C`,
		"roblox-player":                "",
		"roblox:x":                     "",
		"roblox-player:a\nb":           "",
		"--flag":                       "",
		"":                             "",
		`"C:\x.exe" roblox-player:abc`: "",
	} {
		got, err := cleanLink(s, in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("cleanLink(%q) = %q, %v", in, got, err)
		}
	}
}

func TestFillCommand(t *testing.T) {
	const link = "roblox-player:1"
	for in, want := range map[string][2]string{
		`"C:\A B\RobloxPlayerBeta.exe" %1`:         {`C:\A B\RobloxPlayerBeta.exe`, `"C:\A B\RobloxPlayerBeta.exe" roblox-player:1`},
		`"C:\Bloxstrap.exe" -player "%1"`:          {`C:\Bloxstrap.exe`, `"C:\Bloxstrap.exe" -player "roblox-player:1"`},
		`C:\Program Files (x86)\R\Launcher.EXE %1`: {`C:\Program Files (x86)\R\Launcher.EXE`, `"C:\Program Files (x86)\R\Launcher.EXE" roblox-player:1`},
		`C:\R.exe`:         {`C:\R.exe`, `"C:\R.exe"`},
		`"C:\R.exe %1`:     {},
		`R.exe %1`:         {},
		`"C:\run.bat" %1`:  {},
		`rundll32 foo,bar`: {},
		``:                 {},
	} {
		exe, line, err := fillCommand(in, link)
		if exe != want[0] || line != want[1] || (err == nil) != (want[0] != "") {
			t.Errorf("fillCommand(%q) = %q, %q, %v", in, exe, line, err)
		}
	}
}

// useTestScheme gives a test a link type nobody else uses.
func useTestScheme(t *testing.T) (scheme, root string) {
	old := linkSchemes
	scheme = "fdpi-test-link"
	linkSchemes = []string{scheme}
	root = classesKey + scheme
	clean := func() {
		for _, k := range []string{commandKey, openKey, `\shell`, ``} {
			registry.DeleteKey(registry.CURRENT_USER, root+k)
		}
	}
	clean()
	t.Cleanup(func() { clean(); linkSchemes = old })
	return scheme, root
}

func TestClaimAndReleaseLinks(t *testing.T) {
	scheme, root := useTestScheme(t)
	const fdpi = `C:\Users\A B\fdpi\fdpi.exe`
	command := func() string { v, _ := UserString(root+commandKey, ""); return v }

	// Not installed: nothing to do, and nothing left behind.
	if err := ClaimAppLinks(fdpi); err != nil {
		t.Fatal(err)
	}
	releaseAppLinks()
	if keyExists(registry.CURRENT_USER, root) {
		t.Fatal("created a link type for a program that isn't there")
	}

	const v1, v2 = `"C:\Roblox\v1\RobloxPlayerBeta.exe" %1`, `"C:\Roblox\v2\RobloxPlayerBeta.exe" %1`
	SetUserString(root, "URL Protocol", "")
	SetUserString(root+commandKey, "", v1)
	SetUserString(root+commandKey, "version", "v1")
	for range 2 {
		if err := ClaimAppLinks(fdpi); err != nil {
			t.Fatal(err)
		}
	}
	if got := command(); got != `"`+fdpi+`" open-link `+scheme+` "%1"` {
		t.Fatalf("claimed command = %q", got)
	}
	if got, _ := originalLinkCommand(scheme); got != v1 {
		t.Fatalf("original = %q", got)
	}

	// fdpi moved: the original must survive.
	ClaimAppLinks(`D:\fdpi.exe`)
	if got, _ := originalLinkCommand(scheme); got != v1 || !strings.HasPrefix(command(), `"D:\fdpi.exe"`) {
		t.Fatalf("after moving: original = %q, command = %q", got, command())
	}

	// Roblox updates itself, and fdpi takes over again.
	SetUserString(root+commandKey, "", v2)
	if got, _ := originalLinkCommand(scheme); got != v2 {
		t.Fatalf("original right after an update = %q", got)
	}
	ClaimAppLinks(fdpi)
	releaseAppLinks()
	if got := command(); got != v2 {
		t.Fatalf("released command = %q, want %q", got, v2)
	}
	if v, _ := UserString(root+commandKey, "version"); v != "v1" {
		t.Error("lost Roblox's other value")
	}
	for _, v := range [][2]string{{commandKey, originalValue}, {"", createdValue}, {openKey, friendlyName}} {
		if _, ok := UserString(root+v[0], v[1]); ok {
			t.Errorf("%s left behind", v[1])
		}
	}

	// Roblox updates while claimed, and fdpi quits before it notices.
	ClaimAppLinks(fdpi)
	SetUserString(root+commandKey, "", v1)
	releaseAppLinks()
	if got := command(); got != v1 {
		t.Fatalf("released over an update: %q", got)
	}
}

func TestReleaseKeepsExpandString(t *testing.T) {
	_, root := useTestScheme(t)
	const cmd = `"%LOCALAPPDATA%\R\R.exe" %1`
	if err := setUserStringAs(root+commandKey, "", cmd, registry.EXPAND_SZ); err != nil {
		t.Fatal(err)
	}
	ClaimAppLinks(`C:\fdpi.exe`)
	releaseAppLinks()
	if v, typ, err := readCommand(registry.CURRENT_USER, root+commandKey); v != cmd || typ != registry.EXPAND_SZ || err != nil {
		t.Fatalf("%q type %d, %v", v, typ, err)
	}
}

// TestOpenAppLink opens a link with a stand-in for Roblox: this test binary,
// which TestMain turns into a program that writes down what it was given.
func TestOpenAppLink(t *testing.T) {
	scheme, root := useTestScheme(t)
	self, _ := os.Executable()
	out := filepath.Join(t.TempDir(), "out.txt")
	t.Setenv("FDPI_TEST_OUT", out)
	SetUserString(root+commandKey, "", `"`+self+`" -player "%1"`)
	if err := ClaimAppLinks(`C:\fdpi.exe`); err != nil {
		t.Fatal(err)
	}
	for _, proxy := range []string{testProxy, ""} {
		os.Remove(out)
		if err := OpenAppLink(scheme, scheme+`:1+a:b" "c`, proxy); err != nil {
			t.Fatal(err)
		}
		var got []byte
		for i := 0; i < 100 && len(got) == 0; i++ {
			time.Sleep(50 * time.Millisecond)
			got, _ = os.ReadFile(out)
		}
		if want := "-player|" + scheme + ":1+a:b%22%20%22c|" + proxy; string(got) != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if err := OpenAppLink("https", "https://example.com", ""); err == nil {
		t.Error("opened a link type that isn't Roblox's")
	}
}

func TestMain(m *testing.M) {
	if out := os.Getenv("FDPI_TEST_OUT"); out != "" {
		s := strings.Join(append(os.Args[1:], os.Getenv("HTTPS_PROXY")), "|")
		os.WriteFile(out+".tmp", []byte(s), 0o600)
		os.Rename(out+".tmp", out)
		return
	}
	os.Exit(m.Run())
}
