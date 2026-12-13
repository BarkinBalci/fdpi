//go:build !windows

package tray

import "github.com/BarkinBalci/fdpi/internal/platform"

type Tray struct{}

func New(string, bool, Callbacks) *Tray { return &Tray{} }
func (*Tray) SetPaused(bool)            {}
func (*Tray) SetUpdate(string)          {}
func (*Tray) Close()                    {}
func (*Tray) Run() error                { return platform.ErrUnsupported }
