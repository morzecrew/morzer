//go:build !windows

package scm

// newHost is no host: SCM is Windows'.
func newHost() host { return nil }
