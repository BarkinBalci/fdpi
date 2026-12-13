// Package tray shows fdpi's icon in the notification area (next to the
// clock) with a small menu.
package tray

// Callbacks are run on their own goroutine, so they may block.
type Callbacks struct {
	Open        func() // left click, or "Open fdpi"
	TogglePause func()
	OpenLog     func()
	OpenUpdate  func() // the "Update to …" item, shown once SetUpdate is called
	Quit        func()
	// SessionEnding runs when Windows signs out or shuts down. fdpi is about
	// to be stopped; it should put the proxy setting back. It runs on the
	// window thread and must finish quickly.
	SessionEnding func()
}
