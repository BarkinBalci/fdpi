//go:build !windows

package install

import "github.com/BarkinBalci/fdpi/internal/platform"

func Installed() (string, bool)    { return "", false }
func Install(string) error         { return platform.ErrUnsupported }
func Uninstall() error             { return platform.ErrUnsupported }
func UninstallFromTemp(bool) error { return platform.ErrUnsupported }
func StopRunning()                 {}
