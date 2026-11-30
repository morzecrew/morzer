// Command mzproxy is proxylab's proxy as a program, for a container between a
// test and a store the test cannot reach: it prints each address it is asked
// for, and resolves names with the container's own resolver.
package main

import (
	"flag"
	"fmt"
	"net"
	"os"

	"github.com/morzecrew/morzer/test/proxylab"
)

func main() {
	kind := flag.String("kind", proxylab.SOCKS5, "socks5 or http")
	listen := flag.String("listen", ":1080", "address to listen on")
	cutAfter := flag.Int64("cut-after", 0, "close each connection after this many bytes to the store")
	flag.Parse()

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	p := &proxylab.Proxy{Kind: *kind, CutAfter: *cutAfter}
	p.Serve(ln, os.Stdout)
}
