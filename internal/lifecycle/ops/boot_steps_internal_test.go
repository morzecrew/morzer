package ops

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// install-units is the last step of init and of import, so no operation
// reaches its compensation today; a step added after it would. A failed init
// takes every step unit with the others, by the prefix only this installation's
// carry, and the environment files after them (RFC 0075 decision 16).
func TestInstallUnitsCompensationTakesTheStepUnitsAndTheirFiles(t *testing.T) {
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	supervisor := fakes.NewSupervisor()
	supervisor.Present = true
	for _, name := range []string{"demo.service", "demo.boot-x.service", "demo-boot.boot-x.service"} {
		supervisor.Installed[name] = []byte("[Unit]\n")
	}
	d.Supervisor = supervisor
	require.NoError(t, os.MkdirAll(d.Paths.BootDir(), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(d.Paths.BootDir(), "x.env"), nil, 0o600))

	st := &engine.State{}
	st.Set(keyUnitsInstalled, true)
	require.NoError(t, stepInstallUnits(d, "demo", ports.EnableAll).Compensate(context.Background(), st))

	assert.NotContains(t, supervisor.Installed, "demo.service")
	assert.NotContains(t, supervisor.Installed, "demo.boot-x.service")
	assert.Contains(t, supervisor.Installed, "demo-boot.boot-x.service", "another installation's step went too")
	assert.NoDirExists(t, d.Paths.BootDir())
}
