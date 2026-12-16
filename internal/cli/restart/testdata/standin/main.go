// Command standin is a console as restart sees it: it prints its marker,
// moves the binary it is given over its own path, as self-update does, and
// restarts; restarted, it prints its marker and where it was.
package main

import (
	"fmt"
	"os"

	"github.com/morzecrew/morzer/internal/cli/restart"
)

var marker = "unset"

func main() {
	if at := restart.Take(); at != "" {
		fmt.Printf("%s at %s, %q left\n", marker, at, os.Getenv(restart.Env))
		return
	}
	fmt.Println(marker)
	exe, err := os.Executable()
	if err == nil {
		err = os.Rename(os.Args[1], exe)
	}
	if err == nil {
		err = restart.Into("demo/rel")
	}
	fmt.Println(err)
	os.Exit(1)
}
