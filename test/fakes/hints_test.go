package fakes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// What Set was given is what is read back, whatever its caller does next.
func TestHintsKeepsItsOwnCopy(t *testing.T) {
	h := fakes.NewHints()
	values := []string{"serial=1"}
	h.Set("_hint.example.org", values...)
	values[0] = "changed"
	got, err := h.LookupTXT(context.Background(), "_hint.example.org", ports.HintLookup{})
	require.NoError(t, err)
	assert.Equal(t, []string{"serial=1"}, got)
}
