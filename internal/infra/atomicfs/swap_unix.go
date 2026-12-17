//go:build unix

package atomicfs

// RecoverSwap finds nothing to undo: SwapDirs exchanges in one step.
func RecoverSwap(string) (string, error) { return "", nil }
