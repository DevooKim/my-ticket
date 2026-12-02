package main

import (
	"flag"
	"io"
	"os"
)

func main() {
	flag.Usage = func() {
		io.WriteString(flag.CommandLine.Output(), "Usage: mt [--help]\n")
	}
	flag.Parse()
	flag.Usage()
	if flag.NArg() != 0 {
		os.Exit(2)
	}
}
