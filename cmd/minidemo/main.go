//go:build minidemo

// Minidemo prints the running box with alux and his minis: go run -tags minidemo ./cmd/minidemo
package main

import (
	"fmt"

	"github.com/alexbieg/alux/internal/ui"
)

func main() {
	fmt.Println(ui.MiniDemo())
}
