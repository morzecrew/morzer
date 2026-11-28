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
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.BackupPrefix(parts[0], parts[1])
			assert.Error(t, err)
		})
	}
}
