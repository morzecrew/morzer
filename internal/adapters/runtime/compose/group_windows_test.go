package compose

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
)

// A Compose stream is refused on Windows before anything starts: nothing
// there could end the processes Compose starts under it.
func TestAComposeStreamIsRefusedOnWindows(t *testing.T) {
	_, err := startStream(context.Background(), []string{"cmd", "/c", "exit 0"}, ports.RuntimeConfig{}, nil)
	require.ErrorContains(t, err, "not driven on Windows")
}
