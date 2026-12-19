package cli

import (
	"context"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
)

// `morzer __service-run` goes to the service runner before anything else: its
// refusal outside SCM, not cobra's unknown command (RFC 0074 p5#7).
func TestTheServiceRunnerIsHandedOverFirst(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	stderr := os.Stderr
	os.Stderr = w
	code := Execute(context.Background(), BuildInfo{Version: "1.2.3"}, []string{runner.Command, "definition.json"})
	os.Stderr = stderr
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, 2, code)
	assert.Contains(t, string(out), "morzer "+runner.Command+" runs a")
}
