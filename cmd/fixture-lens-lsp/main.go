package main

import (
	"fmt"
	"os"

	"github.com/fixture-lens/fixture-lens/internal/lsp"
)

func main() {
	srv := lsp.NewServer(os.Stdin, os.Stdout)
	if err := srv.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "fixture-lens-lsp: %v\n", err)
		os.Exit(1)
	}
}
