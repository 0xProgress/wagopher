// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"flag"
	"fmt"
	"os"
)

var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()

	if !*showVersion {
		fmt.Fprintln(os.Stderr, "wagopher is not configured yet; use --version")
		os.Exit(2)
	}

	fmt.Println(version)
}
