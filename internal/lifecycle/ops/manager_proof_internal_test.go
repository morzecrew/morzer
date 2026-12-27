package ops

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// proofMachine is a root discovery finds each product under.
func proofMachine(t *testing.T, products ...string) *Deps {
	t.Helper()
	root := t.TempDir()
	for _, product := range products {
		etc := domain.PathsUnder(root, product).EtcDir
		require.NoError(t, os.MkdirAll(etc, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(etc, domain.InstallationFileName), nil, 0o600))
	}
	return &Deps{Paths: domain.PathsUnder(root, "demo")}
}

// hangs is an installation whose target never answers.
func hangs(ctx context.Context, _ string) (*Deps, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A proof that does not end in its time fails every installation it did not
// reach, and still answers (spec 0089 row 7).
func TestAManagerProofThatHangsFails(t *testing.T) {
	was := managerProofTimeout
	managerProofTimeout = 20 * time.Millisecond
	t.Cleanup(func() { managerProofTimeout = was })

	proof, err := ProveManager(context.Background(), proofMachine(t, "demo", "wiki"), hangs)
	require.NoError(t, err)
	require.Len(t, proof.Installations, 2)
	for _, p := range proof.Installations {
		assert.Equal(t, ProofFailed, p.Result)
		assert.Contains(t, p.Message, "did not finish within 20ms")
	}
}

// One stopped by its caller answers nothing, which is not a failed proof.
func TestAManagerProofItsCallerStopsAnswersNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ProveManager(ctx, proofMachine(t, "demo"), hangs)
	require.ErrorIs(t, err, context.Canceled)
}

// A machine with no installation has nothing to refuse, and says so with a
// list, not null.
func TestAManagerProofOfABareMachine(t *testing.T) {
	proof, err := ProveManager(context.Background(), proofMachine(t), hangs)
	require.NoError(t, err)
	assert.NotNil(t, proof.Installations)
	assert.Empty(t, proof.Installations)
}
