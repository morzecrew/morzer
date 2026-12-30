package ops

import (
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// stuckLogs is a runtime whose log read answers nothing and does not look at
// its context.
type stuckLogs struct{ ports.Runtime }

func (stuckLogs) Status(context.Context, ports.RuntimeConfig) ([]ports.ServiceState, error) {
	return []ports.ServiceState{{Name: "app", State: "restarting"}}, nil
}

func (stuckLogs) Logs(context.Context, ports.RuntimeConfig, ports.LogOptions) (io.ReadCloser, error) {
	pr, _ := io.Pipe()
	return pr, nil
}

type noSecrets struct{ ports.SecretStore }

func (noSecrets) Load(context.Context) (domain.SecretSet, error) { return domain.SecretSet{}, nil }

// The rollback waits for the read, so its bound holds whatever a runtime does.
func TestAStuckLogReadDoesNotHoldTheRollback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &Deps{Runtime: stuckLogs{}, Secrets: noSecrets{}, Redactor: logging.NewRedactor()}
		st := &engine.State{}
		st.Set(keyFirstStart, true)
		st.Set(engine.KeyRuntimeConfig, ports.RuntimeConfig{})
		failure := domain.RuntimeError(nil, "never started").WithHint("its own hint")

		began := time.Now()
		err := d.saidOnFirstStart(context.Background(), st, failure)

		require.ErrorIs(t, err, failure)
		assert.Equal(t, "its own hint", domain.AsError(err).Hint)
		assert.Equal(t, firstStartTimeout, time.Since(began))
	})
}
