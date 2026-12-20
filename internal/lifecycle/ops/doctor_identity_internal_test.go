package ops

import (
	"context"
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/test/fakes"
)

// The machine key is judged as init writes it: by its mode on Unix, and by
// its access list on Windows, where Go reports 0444 for every file that is
// not writable and chmod is no remedy.
func TestTheIdentityCheckRemediesWhatItCompares(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, Secrets: fakes.NewSecretStore()}
	require.NoError(t, atomicfs.WriteFile(paths.AgeIdentityFile(), []byte("AGE-SECRET-KEY-1"), 0o400))

	ok := d.checkIdentity().Run(ctx)
	assert.Equal(t, events.CheckOK, ok.Status, ok.Message)

	require.NoError(t, atomicfs.WriteFile(paths.AgeIdentityFile(), []byte("AGE-SECRET-KEY-1"), 0o644))
	wide := d.checkIdentity().Run(ctx)
	assert.Equal(t, events.CheckWarn, wide.Status, wide.Message)
	if runtime.GOOS == "windows" {
		assert.NotContains(t, wide.Remedy, "chmod")
		assert.Contains(t, wide.Message, "access list is not as morzer wrote it")
	} else {
		assert.Contains(t, wide.Remedy, "chmod 400")
		assert.Equal(t, "the age identity is mode 0644, expected 0400", wide.Message)
	}

	require.NoError(t, os.Remove(paths.AgeIdentityFile()))
	assert.Equal(t, events.CheckFail, d.checkIdentity().Run(ctx).Status)
}
