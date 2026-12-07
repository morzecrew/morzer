package verify

import (
	"errors"
	"io"
	"os"

	"github.com/morzecrew/morzer/internal/ports"
)

// MaxSumsSize bounds the reads of a bundle's SHA256SUMS and PQSUMS, which
// nothing vouches for yet: ports.MaxSumsSize, which `release build` also
// refuses to write past.
const MaxSumsSize = ports.MaxSumsSize

// ErrPastBound is a file larger than the bound it was read to.
var ErrPastBound = errors.New("larger than its bound")

// ReadBounded reads the file at path, refusing one past limit bytes rather
// than reading it whole or checking what fits: it stops at limit+1. The error
// for a file that does not exist is returned unwrapped, since a caller
// distinguishes an absent file from one that cannot be read, which is never
// absent.
func ReadBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // a bundle's own file, named by the caller
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, err
	case int64(len(data)) > limit:
		return nil, ErrPastBound
	}
	return data, nil
}
