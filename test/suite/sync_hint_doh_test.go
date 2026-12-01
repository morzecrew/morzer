package suite

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

const hintResolver = "https://dns.example/dns-query"

// sync.hint_resolver takes an https URL with no login, and unset is the
// system resolver again (#484).
func TestTheHintResolverSetting(t *testing.T) {
	r := newHintRig(t)
	for _, bad := range []string{"http://dns.example/dns-query", "https://relay:pw1a2b@dns.example/dns-query"} {
		err := setSettings(t, r.h, map[string]string{"sync.hint_resolver": bad})
		require.Error(t, err, bad)
		assert.NotContains(t, err.Error(), "pw1a2b", "the refusal printed a login")
	}
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.hint_resolver": hintResolver}))
	assert.Equal(t, hintResolver, r.state(t).HintResolver)

	_, err := ops.SetSettings(context.Background(), r.h.Deps, ops.SetSettingsOptions{Unset: []string{"sync.hint_resolver"}})
	require.NoError(t, err)
	assert.Empty(t, r.state(t).HintResolver)
}

// With a resolver, the tick hands it and the sync proxies to the lookup, the
// proxies resolved as the store's are; without one, neither (#484).
func TestTheTickReadsTheHintThroughTheResolverAndTheSyncProxies(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)
	assert.Empty(t, r.hints.Via().Resolver)
	assert.Empty(t, r.hints.Via().Proxies, "the system resolver was handed proxies it cannot use")

	inst := installation(t, r.h)
	inst.Sync.Target = "s3://fleet/state"
	inst.Sync.Proxy = []string{"socks5h://127.0.0.1:1080", "http://127.0.0.1:3128"}
	inst.Sync.HintResolver = hintResolver
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	r.tick(t)
	via := r.hints.Via()
	assert.Equal(t, hintResolver, via.Resolver)
	require.Len(t, via.Proxies, 2)
	assert.Equal(t, "socks5h://127.0.0.1:1080", via.Proxies[0].URL)
	assert.Equal(t, "http://127.0.0.1:3128", via.Proxies[1].URL)
}

// A proxy whose login cannot be read leaves the hint unreadable, and the
// resolver is never asked without it: never a direct path, never a failure.
func TestAHintWhoseProxyCannotBeResolvedIsUnreadable(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.Target = "s3://fleet/state"
	inst.Sync.Proxy = []string{"http://127.0.0.1:3128"}
	inst.Sync.ProxyCredentials = []string{"absent_login"}
	inst.Sync.HintResolver = hintResolver
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	r.hints.Set(hintName, "serial=1")

	r.tick(t)
	assert.Zero(t, r.hints.Reads(), "the hint was read without its proxy")
	assert.Equal(t, domain.HintUnreadable, r.state(t).HintSeen.State)
}

// doctor says the hint is read over HTTPS, and neither it nor the row prints
// the resolver.
func TestTheResolverIsNamedNowhereItIsPublished(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.HintResolver = hintResolver
	inst.Sync.HintSeen = &domain.SyncHint{State: domain.HintOK}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))

	report, err := ops.Doctor(context.Background(), r.h.Deps)
	require.NoError(t, err)
	var found bool
	for _, res := range report.Results {
		if res.ID == "sync.hint" {
			found = true
			assert.Contains(t, res.Message, "over HTTPS")
			assert.NotContains(t, res.Message, "dns.example")
		}
	}
	require.True(t, found, "no sync.hint check")

	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: installation(t, r.h), PublishedAt: domain.NewTime(r.h.Deps.Now())})
	raw, err := json.Marshal(row)
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(raw), "dns.example"), "the row carries the resolver")
}

// A new resolver starts what the hint said afresh, as a new hint does: what
// the last resolver saw is not this one's (#487).
func TestChangingTheResolverForgetsWhatTheHintSaid(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.HintSeen = &domain.SyncHint{State: domain.HintUnreadable, Since: domain.NewTime(r.h.Deps.Now())}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))

	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.hint_resolver": hintResolver}))
	assert.Nil(t, r.state(t).HintSeen, "the system resolver's observation outlived the change")

	inst = installation(t, r.h)
	inst.Sync.HintSeen = &domain.SyncHint{State: domain.HintOK}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	_, err := ops.SetSettings(context.Background(), r.h.Deps, ops.SetSettingsOptions{Unset: []string{"sync.hint_resolver"}})
	require.NoError(t, err)
	assert.Nil(t, r.state(t).HintSeen, "the HTTPS resolver's observation outlived the change")
}

// An unreadable hint read over HTTPS points at that resolver, not the
// system's (#487).
func TestAnUnreadableHintOverHTTPSNamesTheResolverToCheck(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.HintResolver = hintResolver
	inst.Sync.HintSeen = &domain.SyncHint{State: domain.HintUnreadable,
		Since: domain.NewTime(r.h.Deps.Now().Add(-4 * domain.DefaultSyncInterval))}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))

	report, err := ops.Doctor(context.Background(), r.h.Deps)
	require.NoError(t, err)
	var found bool
	for _, res := range report.Results {
		if res.ID == "sync.hint" {
			found = true
			assert.Contains(t, res.Remedy, "sync.hint_resolver")
			assert.NotContains(t, res.Remedy, "this machine's resolver")
		}
	}
	require.True(t, found, "no sync.hint check")
}
