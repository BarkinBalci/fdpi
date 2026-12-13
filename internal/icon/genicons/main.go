// Command genicons writes fdpi's app icon as PNG files for the exe's
// Windows resources. Run by `go generate ./cmd/fdpi`.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/BarkinBalci/fdpi/internal/icon"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: genicons <dir>")
		os.Exit(2)
	}
	for _, s := range []int{16, 24, 32, 48, 64, 256} {
		name := filepath.Join(os.Args[1], fmt.Sprintf("icon%d.png", s))
		if err := os.WriteFile(name, icon.PNG(icon.App(s)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
