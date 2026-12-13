// Package platform holds everything that differs between operating systems:
// the system proxy setting, start-at-sign-in, dialogs, opening windows and
// single-instance checks. Only Windows is implemented for now; other
// systems get stubs that return ErrUnsupported, so adding macOS or Linux
// means adding files here, not changing callers.
package platform

import (
	"errors"
	"os"
)

var ErrUnsupported = errors.New("not supported on this operating system yet")

// dataDirOverride lets tests and development builds keep their files away
// from a real installation.
func dataDirOverride() (string, bool) {
	if d := os.Getenv("FDPI_HOME"); d != "" {
		return d, true
	}
	return "", false
}
