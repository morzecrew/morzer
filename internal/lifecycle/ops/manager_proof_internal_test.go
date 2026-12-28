package ops

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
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
		assert.Equal(t, ports.ProofFailed, p.Result)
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

// Reading files does not stop at the deadline, so one that ends well past it
// failed all the same.
func TestAManagerProofThatEndsLateFails(t *testing.T) {
	was := managerProofTimeout
	managerProofTimeout = time.Millisecond
	t.Cleanup(func() { managerProofTimeout = was })

	d := proofMachine(t, "demo")
	d.State = lateState{}
	targets := &closingTargets{}
	d.Targets = targets
	proof, err := ProveManager(context.Background(), d, func(context.Context, string) (*Deps, error) { return d, nil })
	require.NoError(t, err)
	require.Len(t, proof.Installations, 1)
	assert.Equal(t, ports.ProofFailed, proof.Installations[0].Result)
	assert.Contains(t, proof.Installations[0].Message, "did not finish")
	assert.True(t, targets.closed, "the installation's targets were left open")
}

// closingTargets is a registry that says whether it was closed.
type closingTargets struct {
	ports.BackupTarget
	closed bool
}

func (c *closingTargets) Close() error {
	c.closed = true
	return nil
}

// lateState answers only once the proof's time is up, and answers well.
type lateState struct{ ports.StateStore }

func (lateState) InstallationExists(ctx context.Context) (bool, error) {
	<-ctx.Done()
	return true, nil
}

func (lateState) LoadInstallation(context.Context) (domain.Installation, error) {
	return domain.Installation{}, nil
}

func (lateState) CurrentRelease(context.Context) (domain.ReleaseRecord, error) {
	return domain.ReleaseRecord{}, nil
}

// A directory this process cannot read is left out of the answer: the
// manager that asks refuses the update for it itself.
func TestAManagerProofLeavesOutWhatItCannotRead(t *testing.T) {
	d := proofMachine(t, "demo")
	etc := d.Paths.EtcDir
	require.NoError(t, os.Chmod(etc, 0))
	t.Cleanup(func() { _ = os.Chmod(etc, 0o755) }) // so the directory can be removed
	if _, err := os.Stat(filepath.Join(etc, domain.InstallationFileName)); !errors.Is(err, fs.ErrPermission) {
		t.Skip("this user reads any directory")
	}
	proof, err := ProveManager(context.Background(), d, hangs)
	require.NoError(t, err)
	assert.Empty(t, proof.Installations)
}
