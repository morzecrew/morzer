package atomicfs

import "github.com/morzecrew/morzer/internal/domain"

// SwapDirs has no Windows form: NTFS has no atomic exchange. A release is
// placed with two renames instead, which P2 builds (RFC 0079 decisions 19
// and 27).
func SwapDirs(a, b string) error {
	return domain.Internal(nil,
		"cannot exchange %s and %s: placing a release on Windows is not built yet (RFC 0079 P2)", a, b)
}
