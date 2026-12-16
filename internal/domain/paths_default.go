//go:build !darwin && !windows

package domain

// runRoot holds RunDir: `/run`, a tmpfs.
const runRoot = "/run"

// machineRoot is the root of the production layout: none.
const machineRoot = ""

func sameRoot(a, b string) bool { return a == b }

// sharedDirMode is the mode of the managed directories a container's binds
// pass through. The engine reads the host as root, so they keep other users
// out.
const sharedDirMode = 0o750
