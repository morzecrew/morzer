package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// TestBackupPrefixIsOnePathSegmentPerPart. The prefix addresses one
// installation's backups on a target other installations share, and an
// imported installation keeps whatever id its export carried: an id holding a
// slash or `..` must not become a prefix that names a neighbour's backups, or
// one outside the target.
func TestBackupPrefixIsOnePathSegmentPerPart(t *testing.T) {
	prefix, err := domain.BackupPrefix("demo", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	require.NoError(t, err)
	assert.Equal(t, "backups/demo/inst_01AAAAAAAAAAAAAAAAAAAAAAAA", prefix)

	for name, parts := range map[string][2]string{
		"an empty id":            {"demo", ""},
		"an empty product":       {"", "inst_01A"},
		"a dot":                  {"demo", "."},
		"a parent":               {"demo", ".."},
		"a slash":                {"demo", "inst_01A/../other"},
		"a backslash":            {"demo", `inst_01A\x`},
		"a product with a slash": {"demo/other", "inst_01A"},
		// One segment, and still no id a manager mints (#596).
		"a NUL in the id":     {"demo", "inst_01A\x00"},
		"a newline in the id": {"demo", "inst_01A\nother"},
		"a hidden id":         {"demo", ".inst_01A"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.BackupPrefix(parts[0], parts[1])
			assert.Error(t, err)
		})
	}
}

// TestAttestationPrefixIsOnePathSegmentPerPart. Statements go under the
// installation's own prefix (RFC 0082 decision 1), refused as a backup prefix
// is: a statement placed with `..` in the id would land in a neighbour's prefix,
// or the shared one every installation's credential can list.
func TestAttestationPrefixIsOnePathSegmentPerPart(t *testing.T) {
	prefix, err := domain.AttestationPrefix("demo", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	require.NoError(t, err)
	assert.Equal(t, "attestations/demo/inst_01AAAAAAAAAAAAAAAAAAAAAAAA", prefix)

	for name, parts := range map[string][2]string{
		"an empty id":            {"demo", ""},
		"an empty product":       {"", "inst_01A"},
		"a dot":                  {"demo", "."},
		"a parent":               {"demo", ".."},
		"a slash":                {"demo", "inst_01A/../other"},
		"a backslash":            {"demo", `inst_01A\x`},
		"a product with a slash": {"demo/other", "inst_01A"},
		// One segment, and still no id a manager mints (#596).
		"a NUL in the id":     {"demo", "inst_01A\x00"},
		"a newline in the id": {"demo", "inst_01A\nother"},
		"a hidden id":         {"demo", ".inst_01A"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.AttestationPrefix(parts[0], parts[1])
			require.Error(t, err)
			assert.Contains(t, err.Error(), "attestations", "the refusal names backups for a statement")
		})
	}
}
