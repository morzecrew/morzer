package atomicfs

import (
	"context"

	"github.com/morzecrew/morzer/internal/domain"
)

// GiveTree has nothing to do on Windows, where no engine's user reads the
// data: no runtime with an engine runs there (RFC 0079 decision 15).
func GiveTree(_ context.Context, dir string, uid, gid int) error {
	return domain.Internal(nil, "cannot give %s to %d:%d: there are no uids on Windows", dir, uid, gid)
}
