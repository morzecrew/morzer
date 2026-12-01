package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// A login read from a file goes to the proxy at its position, replacing the
// credentials file's, and an empty one is none: an authority has no secret
// state to name a login in (#492).
func TestALoginFileGoesToTheProxyAtItsPosition(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	file := ports.TargetCredentials{AccessKeyID: "AKIA", SecretAccessKey: "s",
		ProxyUsername: "shared", ProxyPassword: "spw"}

	_, err := ops.StateList(ctx, h.Deps, ops.StateListOptions{TargetOptions: ops.TargetOptions{
		URL: "s3://fleet/state", Credentials: file, Proxies: []string{proxyOne, proxyTwo},
		ProxyLogins: []ops.ProxyLogin{{}, {Username: "relay", Password: "pw"}},
	}})
	require.NoError(t, err)
	assert.Equal(t, []ports.ProxyRoute{{URL: proxyOne}, {URL: proxyTwo, Username: "relay", Password: "pw"}}, fake.Routes,
		"each proxy did not get the login at its position")
}

// One login file per proxy, or none; a login file beside a login named as a
// secret is two answers for the same proxy.
func TestLoginFilesThatDoNotPairWithTheProxiesAreRefused(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	for name, opts := range map[string]ops.TargetOptions{
		"fewer files than proxies": {Proxies: []string{proxyOne, proxyTwo}, ProxyLogins: []ops.ProxyLogin{{}}},
		"more files than proxies":  {Proxies: []string{proxyOne}, ProxyLogins: []ops.ProxyLogin{{}, {}}},
		"files and no proxy":       {ProxyLogins: []ops.ProxyLogin{{Username: "relay", Password: "pw"}}},
		"a file beside a secret": {Proxies: []string{proxyOne}, ProxyCredentials: []string{"proxy_login"},
			ProxyLogins: []ops.ProxyLogin{{Username: "relay", Password: "pw"}}},
	} {
		t.Run(name, func(t *testing.T) {
			fake.Routes = nil
			opts.URL = "s3://fleet/state"
			_, err := ops.StateList(ctx, h.Deps, ops.StateListOptions{TargetOptions: opts})
			require.Error(t, err)
			assert.ErrorIs(t, err, domain.ErrUsage)
			assert.NotContains(t, err.Error(), "pw", "a refusal printed a password")
			assert.Nil(t, fake.Routes, "the target was reached")
		})
	}
}

// A fleet publish refuses login files that do not pair with its proxies
// before it does any work: its scheduled run does not begin.
func TestAFleetPublishRefusesUnpairedLoginsBeforeItRuns(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	h.Deps.Supervisor = h.Supervisor

	_, err := ops.FleetPublish(ctx, h.Deps, ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{
		URL: "s3://fleet/state", Proxies: []string{proxyOne, proxyTwo}, ProxyLogins: []ops.ProxyLogin{{}},
	}})

	require.ErrorIs(t, err, domain.ErrUsage)
	assert.False(t, stamped(h, domain.StampFleet), "the scheduled run began before the flags were checked")
	assert.Nil(t, fake.Routes, "the target was reached")
}
