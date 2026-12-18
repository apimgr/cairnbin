package main

import (
	"fmt"
	"os"

	"github.com/apimgr/cairnbin/src/geoipfixture"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: geoipfixture <output-directory>")
		os.Exit(2)
	}
	if err := geoipfixture.WriteDatabases(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
