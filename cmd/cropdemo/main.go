//go:build cropdemo

// Cropdemo prints the running box with alux and his crops: go run -tags cropdemo ./cmd/cropdemo
package main

import (
	"fmt"

	"github.com/alexbieg/alux/internal/ui"
)

func main() {
	fmt.Println(ui.CropDemo())
}
