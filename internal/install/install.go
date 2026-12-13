// Package install puts fdpi on this computer for the current user (no admin
// rights) and takes it off again.
package install

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/BarkinBalci/fdpi/internal/platform"
)

const (
	AppName    = "fdpi"
	ProjectURL = "https://github.com/BarkinBalci/fdpi"
)

// InstanceName names the lock the running app holds, so others can tell
// it's up. A development copy with its own FDPI_HOME gets its own lock, so
// it never mistakes a real install for itself (or the other way round).
func InstanceName() string {
	home := os.Getenv("FDPI_HOME")
	if home == "" {
		return "fdpi-running"
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(home))))
	return "fdpi-running-" + hex.EncodeToString(sum[:6])
}

// Paths are where an installed fdpi keeps its files.
type Paths struct {
	Dir    string
	Exe    string
	Config string
	Log    string
	Icon   string
}

func GetPaths() (Paths, error) {
	dir, err := platform.DataDir()
	if err != nil {
		return Paths{}, err
	}
	return Paths{
		Dir:    dir,
		Exe:    filepath.Join(dir, "fdpi.exe"),
		Config: filepath.Join(dir, "config.json"),
		Log:    filepath.Join(dir, "fdpi.log"),
		Icon:   filepath.Join(dir, "fdpi.ico"),
	}, nil
}

// IsInstalledCopy reports whether this process is the installed fdpi.exe.
func IsInstalledCopy() bool {
	p, err := GetPaths()
	if err != nil {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	return samePath(self, p.Exe)
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// quoteArg quotes a command-line argument for Windows when it needs it.
func quoteArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// AutostartCommand is the command Windows runs at sign-in.
func AutostartCommand(p Paths) string { return quoteArg(p.Exe) + " run" }
