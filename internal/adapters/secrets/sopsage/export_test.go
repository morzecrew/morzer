package sopsage

import "github.com/morzecrew/morzer/internal/domain"

// The two seams the failure tests drive: a sops that is somewhere else, and a
// clock that does not move.
//
// Unexported in the package itself because nothing outside this directory has
// ever set either -- production takes `sops` from PATH and the real time -- and
// an option only tests pass is an option no test exercises as production leaves
// it.
var (
	WithSOPSBinary = withSOPSBinary
	WithClock      = withClock
)

// WriteMigrationIntent writes a commit's intent record and moves nothing, as a
// crash right after it would leave the files.
func WriteMigrationIntent(m any) error {
	mig, ok := m.(*migration)
	if !ok {
		return domain.Internal(nil, "%T is not this store's migration", m)
	}
	_, err := mig.writeIntent()
	return err
}
