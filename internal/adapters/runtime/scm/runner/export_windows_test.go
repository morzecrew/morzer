//go:build scm

package runner

import "golang.org/x/sys/windows/svc"

// Handler is the handler SCM drives, for a test that sends what SCM lets no
// caller send: a shutdown and a preshutdown.
func Handler(path string) svc.Handler { return &service{path: path} }

// Stopping is stopping, for the race of a stop with the program's own end.
var Stopping = stopping
