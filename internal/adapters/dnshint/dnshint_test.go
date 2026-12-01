package dnshint_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/adapters/dnshint"
)

// A name under .invalid never resolves (RFC 6761), with a resolver or without.
func TestANameThatCannotResolveIsAnError(t *testing.T) {
	_, err := dnshint.New().LookupTXT(context.Background(), "hint.morzer.invalid")
	assert.Error(t, err)
}
