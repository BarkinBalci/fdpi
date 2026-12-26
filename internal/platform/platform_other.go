//go:build !windows

package platform

import (
	"fmt"
	"os"
	"path/filepath"
)

func Init() {}

func DataDir() (string, error) {
	if d, ok := dataDirOverride(); ok {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "fdpi"), nil
}

func EnableSystemProxy(string) (func(), error) { return nil, ErrUnsupported }
func DisableSystemProxyIfOurs(string)          {}

func EnableAppProxy(string) error              { return ErrUnsupported }
func DisableAppProxy()                         {}
func AppProxy() string                         { return "" }
func ClaimAppLinks(string) error               { return ErrUnsupported }
func OpenAppLink(string, string, string) error { return ErrUnsupported }

func SetAutostart(string, string) error { return ErrUnsupported }
func RemoveAutostart(string) error      { return ErrUnsupported }
func AutostartEnabled(string) bool      { return false }

type Answer int

const (
	AnswerOK Answer = iota + 1
	AnswerCancel
	AnswerYes
	AnswerNo
)

func Info(title, text string)                  { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }
func Warn(title, text string)                  { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }
func Error(title, text string)                 { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }
func Ask(string, string) bool                  { return false }
func AskYesNoCancel(string, string) Answer     { return AnswerCancel }
func ShellOpen(string) error                   { return ErrUnsupported }
func OpenAppWindow(string) error               { return ErrUnsupported }
func ClaimSingleInstance(string) (bool, error) { return true, nil }
func InstanceRunning(string) bool              { return false }
func AttachParentConsole()                     {}

func TerminateProcessesAt(string) int                             { return 0 }
func StartDetached(string, ...string) error                       { return ErrUnsupported }
func RemoveDirLater(string) error                                 { return ErrUnsupported }
func DeleteAfterExit(string) error                                { return ErrUnsupported }
func CreateShortcut(string, string, string, string, string) error { return ErrUnsupported }
func StartMenuDir() string                                        { return "" }
