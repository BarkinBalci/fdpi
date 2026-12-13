package main

// The exe's Windows resources: its icon (drawn by internal/icon), a
// manifest (modern dialogs, sharp on high-DPI screens).
//go:generate go run ../../internal/icon/genicons winres
//go:generate go tool -modfile=../../tools/go.mod go-winres make --in winres/winres.json --out rsrc --arch amd64,arm64
