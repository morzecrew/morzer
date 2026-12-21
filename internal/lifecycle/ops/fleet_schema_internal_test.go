package ops

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// `state publish` states the fleet schema only to a manager later than 0.22.0,
// whose parser reads it; 0.22.0 and before refuse a key they do not know, and a
// dev build reports 0.0.0 (#551).
func TestTheFleetSchemaGoesOnlyToAManagerThatReadsIt(t *testing.T) {
	for version, reads := range map[string]bool{
		"0.23.0": true, "0.22.1": true, "0.23.0-rc.1": true, "1.0.0+build.5": true,
		"0.22.0": false, "0.21.0": false, "0.22.0-rc.1": false, "0.0.0": false, "dev": false, "": false,
	} {
		assert.Equal(t, reads, readsFleetSchema(version), "%q", version)
	}
}

// Production leaves Deps.FleetSchema zero, which reads and states the newest
// schema this manager reads, a release ahead of the one it writes when a
// writer waits for its reader (RFC 0076 decision 2).
func TestAManagerReadsAndStatesItsOwnFleetSchema(t *testing.T) {
	assert.Equal(t, domain.FleetReadSchema, (&Deps{}).fleetSchema())
	assert.GreaterOrEqual(t, domain.FleetReadSchema, domain.FleetSchemaVersion)
	assert.Equal(t, 6, (&Deps{FleetSchema: 6}).fleetSchema())
}

// `state publish` compresses a document only for a manager at 0.26.0 or later,
// the first that reads one (#748); any other, a 0.26.0 prerelease and a dev
// build's 0.0.0 among them, gets it plain (RFC 0076 decision 2, #726).
func TestACompressedDocumentGoesOnlyToAManagerThatReadsIt(t *testing.T) {
	for version, reads := range map[string]bool{
		"0.26.0": true, "0.26.1": true, "0.27.0-rc.1": true, "1.0.0": true,
		"0.25.0": false, "0.26.0-rc.1": false, "0.0.0": false, "dev": false, "": false,
	} {
		assert.Equal(t, reads, readsCompressedDocuments(version), "%q", version)
	}
}

// What `state publish` compresses, up to the 1 MiB a document may hold, is a
// frame the reader takes back whole, the window it asks for within its bound.
func TestACompressedDocumentReadsBackAsWritten(t *testing.T) {
	doc := "api_version: selfhost/v1alpha1\nkind: desired-state\nproduct: demo\ninstallation: inst_01\n" +
		"serial: 7\nissued_at: 2026-08-03T11:00:00Z\nexpires_at: 2026-08-10T11:00:00Z\n" +
		"parameters:\n  log_level: debug\n"
	full := doc + strings.Repeat("#", ChangeDocumentLimit-len(doc)-1) + "\n"
	for name, plain := range map[string]string{"small": doc, "at the limit": full} {
		t.Run(name, func(t *testing.T) {
			sealed, err := compressedDocument([]byte(plain))
			require.NoError(t, err)
			assert.True(t, bytes.HasPrefix(sealed, zstdMagic))
			back, err := decompressedDocument(sealed)
			require.NoError(t, err)
			assert.Equal(t, plain, string(back))
		})
	}
}
