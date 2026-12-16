package ops

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// The suite drives the case it can stage -- a hook reporting a schema the old
// release cannot read, and one it can. These are the branches no fixture
// reaches: a hook that reports nothing, a fallback whose manifest could not be
// read, a release declaring its migrations one-way, and an operation with no
// fallback at all.
func TestTheWayBackClosesOnlyWhenTheFallbackCannotRead(t *testing.T) {
	v := domain.MustParseVersion
	oldRelease := fallbackRelease{
		Version: v("1.2.0"), Known: true,
		Compatibility: domain.Compatibility{DatabaseSchemaMax: 12, RollbackSafe: true},
	}
	newRelease := func(produces int, rollbackSafe bool) domain.Release {
		var rel domain.Release
		rel.Manifest.Metadata.Version = v("1.3.0")
		rel.Manifest.Compatibility = domain.Compatibility{
			DatabaseSchemaProduces: produces, RollbackSafe: rollbackSafe,
		}
		return rel
	}

	for _, tc := range []struct {
		name     string
		fallback *fallbackRelease
		rel      domain.Release
		reported int
		closes   bool
	}{
		{"no fallback: apply, rollback, a first install", nil, newRelease(14, true), 14, false},
		{"reported schema the fallback reads", &oldRelease, newRelease(14, true), 12, false},
		{"reported schema beyond it", &oldRelease, newRelease(12, true), 14, true},
		{"nothing reported, the declaration is beyond it", &oldRelease, newRelease(14, true), 0, true},
		{"nothing reported or declared, release says rollback is safe", &oldRelease, newRelease(0, true), 0, false},
		{"migrations declared one-way", &oldRelease, newRelease(12, false), 12, true},
		{"fallback manifest unreadable", &fallbackRelease{Version: v("1.2.0")}, newRelease(12, true), 12, true},
		// A fallback from before the product declared a schema says
		// nothing about reading one (#789).
		{"fallback declares no schema max", &fallbackRelease{
			Version: v("1.2.0"), Known: true, Compatibility: domain.Compatibility{RollbackSafe: true},
		}, newRelease(3, true), 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &engine.State{}
			if tc.fallback != nil {
				st.Set(engine.KeyFallbackRelease, *tc.fallback)
			}
			passIfFallbackCannotRead(st, tc.rel, "", tc.reported)
			assert.Equal(t, tc.closes, st.PointOfNoReturn() != "", "reason: %q", st.PointOfNoReturn())
		})
	}
}

// Only a restore that may put a database back is asked whether the release can
// read its schema (#789). The files run the restore hook, which is handed the
// database dump too; the volumes alone, or a backup that holds no database,
// leave the schema as it is.
func TestOnlyARestoreThatPutsADatabaseBackIsAskedAboutItsSchema(t *testing.T) {
	withDB := ports.BackupManifest{Components: []ports.ComponentRecord{
		{Component: ports.ComponentDatabase}, {Component: ports.ComponentVolumes},
	}}
	volumesOnly := ports.BackupManifest{Components: []ports.ComponentRecord{{Component: ports.ComponentVolumes}}}

	assert.True(t, putsBackDatabase(withDB, nil), "everything includes the database")
	assert.True(t, putsBackDatabase(withDB, []ports.Component{ports.ComponentDatabase}))
	assert.True(t, putsBackDatabase(withDB, []ports.Component{ports.ComponentFiles}),
		"the files run the restore hook, which reads the database dump too")
	assert.False(t, putsBackDatabase(withDB, []ports.Component{ports.ComponentVolumes}))
	assert.False(t, putsBackDatabase(volumesOnly, nil), "the backup holds no database")

	// A hook artifact is labelled a database by its name alone: a dump named
	// `dump` is recorded as files, and the hook still loads it.
	dumpNamedOtherwise := ports.BackupManifest{Components: []ports.ComponentRecord{{Component: ports.ComponentFiles}}}
	assert.True(t, putsBackDatabase(dumpNamedOtherwise, nil))
	assert.True(t, putsBackDatabase(dumpNamedOtherwise, []ports.Component{ports.ComponentDatabase}))
}
