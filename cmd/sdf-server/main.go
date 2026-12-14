package main

import (
	"os"

	"github.com/paulpham157/sdf/internal/sdfserver"
)

func main() {
	os.Exit(sdfserver.Main(os.Args[1:]))
}
