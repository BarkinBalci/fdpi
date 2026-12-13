//go:build windows

package install

import (
	"debug/pe"
	"os"
	"path/filepath"
	"testing"
)

func subsystem(t *testing.T, path string) uint16 {
	t.Helper()
	f, err := pe.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return h.Subsystem
	case *pe.OptionalHeader32:
		return h.Subsystem
	}
	t.Fatal("no optional header")
	return 0
}

func TestMakeWindowless(t *testing.T) {
	self, _ := os.Executable()
	dst := filepath.Join(t.TempDir(), "copy.exe")
	if err := copyFile(self, dst); err != nil {
		t.Fatal(err)
	}
	if got := subsystem(t, dst); got != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		t.Fatalf("before: subsystem %d, want console", got)
	}
	for range 2 { // second run must be a no-op
		if err := makeWindowless(dst); err != nil {
			t.Fatal(err)
		}
	}
	if got := subsystem(t, dst); got != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatalf("after: subsystem %d, want GUI", got)
	}
}

func TestPathsUseOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FDPI_HOME", dir)
	p, err := GetPaths()
	if err != nil {
		t.Fatal(err)
	}
	if p.Exe != filepath.Join(dir, "fdpi.exe") || p.Config != filepath.Join(dir, "config.json") {
		t.Fatalf("%+v", p)
	}
	if IsInstalledCopy() {
		t.Fatal("test binary is not the installed copy")
	}
}

func TestQuoteArg(t *testing.T) {
	for in, want := range map[string]string{
		`-v`:                 `-v`,
		`C:\Users\A B\x.exe`: `"C:\Users\A B\x.exe"`,
		``:                   `""`,
	} {
		if got := quoteArg(in); got != want {
			t.Errorf("quoteArg(%q) = %q, want %q", in, got, want)
		}
	}
}
