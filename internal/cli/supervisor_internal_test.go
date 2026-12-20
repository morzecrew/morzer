//go:build linux || darwin

package cli

import (
	"context"
	"reflect"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// A tree under --root gets no units: the supervisor says it is not available,
// and refuses to install any (#821). The machine's tree, and on Linux the
// user's, get theirs as before.
func TestOnlyATreeUnderRootGetsNoUnits(t *testing.T) {
	ctx := context.Background()
	runner := fakes.NewScripted()
	under := newSupervisor(runner, domain.PathsUnder(t.TempDir(), "demo"))
	assert.True(t, underRoot(under))
	assert.False(t, under.Available(ctx))
	err := under.InstallUnits(ctx, nil, ports.EnableAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a tree under --root gets no ")
	assert.Empty(t, runner.Calls())

	assert.False(t, underRoot(newSupervisor(runner, domain.DefaultPaths("demo"))), "the machine's tree")
	if runtime.GOOS == "linux" {
		user := domain.UserPaths(t.TempDir(), t.TempDir(), "demo")
		assert.False(t, underRoot(newSupervisor(runner, user)), "the user's tree")
	}
}

// underRoot reads whether newSupervisor gave the adapter its UnderRoot option,
// which nothing but the adapter's own behaviour shows.
func underRoot(s ports.Supervisor) bool {
	return reflect.ValueOf(s).Elem().FieldByName("underRoot").Bool()
}
