package minisign

import (
	"io/fs"
	"os"
	"syscall"
)

// openKeyFile refuses a link or other reparse point, which Windows' open would
// follow. Checked before the open: only an administrator can put one in the
// protected tree between the two (RFC 0079 decision 2).
func openKeyFile(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		return nil, syscall.ELOOP
	}
	return os.Open(path)
}
