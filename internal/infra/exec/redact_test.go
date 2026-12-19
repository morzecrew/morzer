package exec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
)

// A value the cut split keeps no prefix at the end, and a whole one is
// scrubbed anywhere.
func TestRedactCutDropsAValueTheCutSplit(t *testing.T) {
	values := []string{"example-secret-value", "another-secret"}
	assert.Equal(t, "pad ", exec.RedactCut(values, "pad example-secret-valu"))
	assert.Equal(t, "a "+domain.Redacted+" b ", exec.RedactCut(values, "a example-secret-value b exam"))
	assert.Equal(t, "nothing to cut", exec.RedactCut(values, "nothing to cut"))
}
