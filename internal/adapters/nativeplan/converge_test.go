package nativeplan_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// manager is a service manager that records each call, and answers Installed
// from what the calls left.
type manager struct {
	installed map[string]nativeplan.Installed
	calls     []string
	fail      string
}

func newManager() *manager { return &manager{installed: map[string]nativeplan.Installed{}} }

func (m *manager) Installed(context.Context) ([]nativeplan.Installed, error) {
	return slices.Collect(maps.Values(m.installed)), nil
}

func (m *manager) record(call, service string) error {
	m.calls = append(m.calls, call+" "+service)
	if m.fail == call+" "+service {
		return errors.New("refused")
	}
	return nil
}

func (m *manager) Write(_ context.Context, def nativeplan.Definition) error {
	i := m.installed[def.Service]
	i.Service, i.Digest, i.DependsOn, i.AtBoot = def.Service, def.Digest, def.DependsOn, def.AtBoot
	m.installed[def.Service] = i
	return m.record("write", def.Service)
}

func (m *manager) Start(_ context.Context, s string) error { return m.run("start", s) }

func (m *manager) Restart(_ context.Context, s string) error { return m.run("restart", s) }

// run loads a service's written definition, unless the call fails, which
// leaves whatever ran running.
func (m *manager) run(call, s string) error {
	if err := m.record(call, s); err != nil {
		return err
	}
	i := m.installed[s]
	i.Running, i.Loaded = true, i.Digest
	m.installed[s] = i
	return nil
}

func (m *manager) Remove(_ context.Context, s string) error {
	delete(m.installed, s)
	return m.record("remove", s)
}

// waiter records each wait in the manager's calls, so the two read as one
// sequence, and fails the checks of the service named. A blocking waiter
// waits until its context ends, as a check that never passes does.
type waiter struct {
	m     *manager
	fail  string
	block bool
}

func (w waiter) WaitReady(ctx context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	if w.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var out []ports.HealthResult
	for _, s := range specs {
		w.m.calls = append(w.m.calls, "wait "+s.Check.Name)
		out = append(out, ports.HealthResult{Name: s.Check.Name, OK: s.Check.Name != w.fail, Message: "refused"})
	}
	return out, nil
}

func (waiter) CheckOnce(context.Context, []ports.CheckSpec) ([]ports.HealthResult, error) {
	return nil, nil
}

var cfg = ports.RuntimeConfig{Env: env}

// converge runs one Up, then clears the calls, so a test reads only the next.
func converge(t *testing.T, p nativeplan.Plan, m *manager, l *locator, opts ports.UpOptions) []string {
	t.Helper()
	m.calls = nil
	require.NoError(t, p.Converge(context.Background(), m, waiter{m: m}, cfg, l.locate, opts))
	return m.calls
}

func installed(t *testing.T) (nativeplan.Plan, *manager) {
	t.Helper()
	p, m := mustParse(t, services), newManager()
	converge(t, p, m, newLocator(), ports.UpOptions{})
	return p, m
}

func TestAFirstUpWritesAndStartsEachInOrder(t *testing.T) {
	p, m := mustParse(t, services), newManager()
	assert.Equal(t, []string{
		"write killswitch", "start killswitch",
		"write xray", "start xray", "wait xray.health[0]",
	}, converge(t, p, m, newLocator(), ports.UpOptions{}))
	assert.Empty(t, converge(t, p, m, newLocator(), ports.UpOptions{}), "an Up with nothing changed does nothing")
}

// §5.4's whole point: a payload update restarts the proxy and leaves the kill
// switch running, and an undo does the same back.
func TestAPayloadUpdateRestartsItsServiceAlone(t *testing.T) {
	p, m := installed(t)
	l := newLocator()
	l.digests["xray"] = "sha256:bb"
	assert.Equal(t, []string{"write xray", "restart xray", "wait xray.health[0]"},
		converge(t, p, m, l, ports.UpOptions{}))

	assert.Equal(t, []string{"write xray", "restart xray", "wait xray.health[0]"},
		converge(t, p, m, newLocator(), ports.UpOptions{}), "the undo")
}

// A restart that fails leaves the old definition running under the new one,
// so an undo rewrites the file and leaves the process alone, and a retry
// loads what was written (§5.4).
func TestARestartThatFailedIsConverged(t *testing.T) {
	p, m := installed(t)
	update := newLocator()
	update.digests["xray"] = "sha256:bb"
	failRestart := func() {
		t.Helper()
		m.fail = "restart xray"
		require.Error(t, p.Converge(context.Background(), m, waiter{m: m}, cfg, update.locate, ports.UpOptions{}))
		m.fail = ""
	}

	failRestart()
	assert.Equal(t, []string{"write xray"}, converge(t, p, m, newLocator(), ports.UpOptions{}),
		"the undo puts the old definition back under the process still running it")
	failRestart()
	assert.Equal(t, []string{"restart xray", "wait xray.health[0]"}, converge(t, p, m, update, ports.UpOptions{}),
		"a retry loads what was written")
}

// A restart does not cascade: the proxy keeps running while the kill switch it
// depends on is replaced.
func TestAChangedDependencyLeavesItsDependantRunning(t *testing.T) {
	p, m := installed(t)
	l := newLocator()
	l.digests["killswitch"] = "sha256:22"
	assert.Equal(t, []string{"write killswitch", "restart killswitch"}, converge(t, p, m, l, ports.UpOptions{}))
}

// A dependant starts once what it depends on is healthy, not merely started.
func TestADependantWaitsForItsDependency(t *testing.T) {
	p, m := mustParse(t, services, "services:\n  killswitch:\n    health: [{type: tcp, address: \"127.0.0.1:9\"}]\n"),
		newManager()
	assert.Equal(t, []string{
		"write killswitch", "start killswitch", "wait killswitch.health[0]",
		"write xray", "start xray", "wait xray.health[0]",
	}, converge(t, p, m, newLocator(), ports.UpOptions{}))
}

// §5.4: a service is (re)started once each service it depends on is healthy,
// one this Up left alone included, and a failing check leaves it untouched.
func TestADependantWaitsForADependencyLeftAlone(t *testing.T) {
	p, m := mustParse(t, services, "services:\n  killswitch:\n    health: [{type: tcp, address: \"127.0.0.1:9\"}]\n"),
		newManager()
	converge(t, p, m, newLocator(), ports.UpOptions{})
	assert.Empty(t, converge(t, p, m, newLocator(), ports.UpOptions{}), "nothing (re)started, nothing checked")
	l := newLocator()
	l.digests["xray"] = "sha256:bb"
	assert.Equal(t, []string{"wait killswitch.health[0]", "write xray", "restart xray", "wait xray.health[0]"},
		converge(t, p, m, l, ports.UpOptions{}))

	m.calls = nil
	l.digests["xray"] = "sha256:cc"
	err := p.Converge(context.Background(), m, waiter{m: m, fail: "killswitch.health[0]"}, cfg, l.locate,
		ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `service "killswitch" did not become healthy`)
	assert.Equal(t, []string{"wait killswitch.health[0]"}, m.calls, "the proxy is left as it was")
}

func TestForceRecreateRestartsWhatItNames(t *testing.T) {
	p, m := installed(t)
	assert.Equal(t, []string{"restart xray", "wait xray.health[0]"},
		converge(t, p, m, newLocator(), ports.UpOptions{ForceRecreate: true, Services: []string{"xray"}}))
	assert.Equal(t, []string{"restart killswitch", "restart xray", "wait xray.health[0]"},
		converge(t, p, m, newLocator(), ports.UpOptions{ForceRecreate: true}))
}

func TestAnUpOfOneServiceBringsWhatItDependsOn(t *testing.T) {
	p, m := mustParse(t, services), newManager()
	assert.Equal(t, []string{"write killswitch", "start killswitch", "write xray", "start xray", "wait xray.health[0]"},
		converge(t, p, m, newLocator(), ports.UpOptions{Services: []string{"xray"}}))

	p, m = mustParse(t, services), newManager()
	assert.Equal(t, []string{"write killswitch", "start killswitch"},
		converge(t, p, m, newLocator(), ports.UpOptions{Services: []string{"killswitch"}}))

	m.calls = nil
	err := p.Converge(context.Background(), m, waiter{m: m}, cfg, newLocator().locate,
		ports.UpOptions{Services: []string{"ghost"}})
	require.Error(t, err)
	assert.Equal(t, domain.CodeUsage, domain.AsError(err).Code)
	assert.Empty(t, m.calls)
}

// A task is run, never started, so an Up naming one is refused rather than
// returning having started nothing.
func TestAnUpNamingAOneShotTaskIsRefused(t *testing.T) {
	p, m := mustParse(t, services+`  migrate:
    program: {image: xray, path: migrate}
    user: proxy
    oneshot: true
`), newManager()
	err := p.Converge(context.Background(), m, waiter{m: m}, cfg, newLocator().locate,
		ports.UpOptions{Services: []string{"migrate"}})
	require.Error(t, err)
	assert.Equal(t, domain.CodeUsage, domain.AsError(err).Code)
	assert.Contains(t, err.Error(), `service "migrate" is a one-shot task`)
	assert.Empty(t, m.calls)
}

// What the manager has is reconciled from, not what the last Up did: a stopped
// service is started, one with no recorded digest is rewritten, and one the
// plan no longer has is removed once the rest are up.
func TestConvergeReconcilesFromWhatTheManagerHas(t *testing.T) {
	p, m := installed(t)
	m.installed["killswitch"] = nativeplan.Installed{Service: "killswitch", Digest: m.installed["killswitch"].Digest, AtBoot: true}
	m.installed["xray"] = nativeplan.Installed{Service: "xray", Running: true}
	m.installed["guard"] = nativeplan.Installed{Service: "guard", Running: true}

	assert.Equal(t, []string{"start killswitch", "write xray", "restart xray", "wait xray.health[0]"},
		converge(t, p, m, newLocator(), ports.UpOptions{}), "an orphan is left without RemoveOrphans")
	assert.Equal(t, []string{"wait xray.health[0]", "remove guard"},
		converge(t, p, m, newLocator(), ports.UpOptions{RemoveOrphans: true}))
}

// A service that comes to read a secret moves out of what launchd loads at
// boot: it is rewritten, and keeps running (decision 28).
func TestAChangeOfKindRewritesWithoutARestart(t *testing.T) {
	p, m := installed(t)
	assert.True(t, m.installed["killswitch"].AtBoot)
	cfg := ports.RuntimeConfig{Env: env, SecretReaders: []string{"killswitch"}}
	m.calls = nil
	require.NoError(t, p.Converge(context.Background(), m, waiter{m: m}, cfg, newLocator().locate, ports.UpOptions{}))
	assert.Equal(t, []string{"write killswitch"}, m.calls)
	assert.False(t, m.installed["killswitch"].AtBoot)
	assert.False(t, m.installed["xray"].AtBoot, "it declares depends_on")
}

// A service a release turns into a one-shot task leaves behind the definition
// it ran under, which an Up of the whole plan removes as it removes a dropped
// service; an Up limited to some services leaves it.
func TestAServiceTurnedIntoATaskIsRemoved(t *testing.T) {
	_, m := installed(t)
	other := mustParse(t, strings.Replace(services, "    depends_on: [killswitch]\n", "", 1),
		"services:\n  killswitch:\n    oneshot: true\n")
	assert.Equal(t, []string{"write xray"},
		converge(t, other, m, newLocator(), ports.UpOptions{RemoveOrphans: true, Services: []string{"xray"}}))
	assert.Equal(t, []string{"wait xray.health[0]", "remove killswitch"},
		converge(t, other, m, newLocator(), ports.UpOptions{RemoveOrphans: true}))
	assert.NotContains(t, m.installed, "killswitch")
}

// A service an operator holds stopped is rewritten and left down, however it
// changed or ForceRecreate names it (decision 27).
func TestAHeldServiceIsLeftAsTheOperatorLeftIt(t *testing.T) {
	p, m := installed(t)
	i := m.installed["killswitch"]
	i.Running, i.Loaded, i.Held = false, "", true
	m.installed["killswitch"] = i
	l := newLocator()
	l.digests["killswitch"] = "sha256:22"
	assert.Equal(t, []string{"write killswitch"}, converge(t, p, m, l, ports.UpOptions{}))
	assert.Empty(t, converge(t, p, m, l, ports.UpOptions{ForceRecreate: true, Services: []string{"killswitch"}}))
}

// A service that depends on a held one is left as it is too, however it
// changed: started, it would run without what it depends on (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md,
// the review of #641).
func TestADependantOfAHeldServiceIsLeftAsItIs(t *testing.T) {
	p, m := installed(t)
	ks := m.installed["killswitch"]
	ks.Running, ks.Loaded, ks.Held = false, "", true
	m.installed["killswitch"] = ks
	xray := m.installed["xray"]
	xray.Running = false
	m.installed["xray"] = xray
	l := newLocator()
	l.digests["xray"] = "sha256:33"
	assert.Equal(t, []string{"write xray"}, converge(t, p, m, l, ports.UpOptions{}))

	xray = m.installed["xray"]
	xray.Running = true
	m.installed["xray"] = xray
	assert.Empty(t, converge(t, p, m, l, ports.UpOptions{ForceRecreate: true}))
}

// A stopped service is started, not restarted, whether its definition changed
// or ForceRecreate names it.
func TestAStoppedServiceIsStartedWhatever(t *testing.T) {
	p, m := installed(t)
	m.installed["killswitch"] = nativeplan.Installed{Service: "killswitch", Digest: m.installed["killswitch"].Digest, AtBoot: true}
	l := newLocator()
	l.digests["killswitch"] = "sha256:22"
	assert.Equal(t, []string{"write killswitch", "start killswitch"}, converge(t, p, m, l, ports.UpOptions{}))

	m.installed["killswitch"] = nativeplan.Installed{Service: "killswitch", Digest: m.installed["killswitch"].Digest, AtBoot: true}
	assert.Equal(t, []string{"start killswitch"},
		converge(t, p, m, l, ports.UpOptions{ForceRecreate: true, Services: []string{"killswitch"}}))
}

// renamedGuard is services with its kill switch renamed guard.
const renamedGuard = `services:
  guard:
    program: {release: bin/killswitch}
    user: proxy
  xray:
    program: {image: xray, path: xray}
    args: [run, -c, "${DEMO_PARAM_CONFIG}"]
    environment:
      XRAY_LOCATION_ASSET: "${DEMO_PARAM_ASSETS:-/usr/share/xray}"
    user: proxy
    depends_on: [guard]
    health:
      - type: tcp
        address: 127.0.0.1:1080
`

func TestARenamedGuardIsRemovedLast(t *testing.T) {
	_, m := installed(t)
	assert.Equal(t, []string{"write guard", "start guard", "write xray", "wait xray.health[0]", "remove killswitch"},
		converge(t, mustParse(t, renamedGuard), m, newLocator(), ports.UpOptions{RemoveOrphans: true}),
		"the proxy's record names its new guard, and it is not restarted")
}

// What a release dropped is removed only once every service it declares
// passes its checks, so a renamed guard an earlier Up left running, its
// checks failing, does not take the old one down (§5.4).
func TestADroppedGuardOutlivesAFailingReplacement(t *testing.T) {
	_, m := installed(t)
	p := mustParse(t, strings.Replace(renamedGuard, "  xray:",
		"    health:\n      - type: tcp\n        address: 127.0.0.1:9\n  xray:", 1))
	failing := waiter{m: m, fail: "guard.health[0]"}
	opts := ports.UpOptions{RemoveOrphans: true}
	require.Error(t, p.Converge(context.Background(), m, failing, cfg, newLocator().locate, opts))

	m.calls = nil
	require.Error(t, p.Converge(context.Background(), m, failing, cfg, newLocator().locate, opts))
	assert.Equal(t, []string{"write xray", "wait guard.health[0]"}, m.calls, "the old guard stays")

	assert.Equal(t, []string{"wait guard.health[0]", "wait xray.health[0]", "remove killswitch"},
		converge(t, p, m, newLocator(), opts))
}

// §5.4 stops services in reverse: what a release drops is removed dependants
// first, by what each recorded when it was written, and a one-shot task it
// declares is not dropped, though Up never starts it.
func TestDroppedServicesAreRemovedDependantsFirst(t *testing.T) {
	_, m := installed(t)
	m.installed["migrate"] = nativeplan.Installed{Service: "migrate"}
	other := mustParse(t, `services:
  dns:
    program: {release: bin/dns}
    user: proxy
  migrate:
    program: {release: bin/migrate}
    user: proxy
    oneshot: true
`)
	// A record under a task's name goes too: a task has none of its own.
	assert.Equal(t, []string{"write dns", "start dns", "remove migrate", "remove xray", "remove killswitch"},
		converge(t, other, m, newLocator(), ports.UpOptions{RemoveOrphans: true}))

	// Records no plan writes, depending on each other, go by name.
	m.installed["b"] = nativeplan.Installed{Service: "b", DependsOn: []string{"a"}}
	m.installed["a"] = nativeplan.Installed{Service: "a", DependsOn: []string{"b"}}
	assert.Equal(t, []string{"remove a", "remove b"},
		converge(t, other, m, newLocator(), ports.UpOptions{RemoveOrphans: true}))
}

// A change of depends_on alone rewrites the record without a restart, so a
// later release dropping both services removes them in the order they had.
func TestADependencyOnlyChangeIsRecorded(t *testing.T) {
	unordered := mustParse(t, strings.Replace(services, "    depends_on: [killswitch]\n", "", 1))
	m := newManager()
	converge(t, unordered, m, newLocator(), ports.UpOptions{})
	assert.Equal(t, []string{"write xray"}, converge(t, mustParse(t, services), m, newLocator(), ports.UpOptions{}))
	assert.Equal(t, []string{"killswitch"}, m.installed["xray"].DependsOn)
	assert.Empty(t, converge(t, mustParse(t, services), m, newLocator(), ports.UpOptions{}))

	other := mustParse(t, "services:\n  dns:\n    program: {release: bin/dns}\n    user: proxy\n")
	assert.Equal(t, []string{"write dns", "start dns", "remove xray", "remove killswitch"},
		converge(t, other, m, newLocator(), ports.UpOptions{RemoveOrphans: true}))
}

// An Up limited to some services removes nothing, since what replaces a
// removed guard may lie outside the limit; the next whole Up does.
func TestAnUpOfSomeServicesRemovesNothing(t *testing.T) {
	_, m := installed(t)
	renamed := mustParse(t, renamedGuard)
	assert.Equal(t, []string{"write guard", "start guard"},
		converge(t, renamed, m, newLocator(), ports.UpOptions{RemoveOrphans: true, Services: []string{"guard"}}))
	assert.Equal(t, []string{"write xray", "wait xray.health[0]", "remove killswitch"},
		converge(t, renamed, m, newLocator(), ports.UpOptions{RemoveOrphans: true}))
}

func TestConvergeStopsAtTheFirstFailure(t *testing.T) {
	p, m := mustParse(t, services), newManager()
	err := p.Converge(context.Background(), m, waiter{m: m, fail: "xray.health[0]"}, cfg, newLocator().locate,
		ports.UpOptions{RemoveOrphans: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `service "xray" did not become healthy: xray.health[0]: refused`)

	m = newManager()
	m.fail = "start killswitch"
	err = p.Converge(context.Background(), m, waiter{m: m}, cfg, newLocator().locate, ports.UpOptions{})
	require.Error(t, err)
	assert.Equal(t, []string{"write killswitch", "start killswitch"}, m.calls, "nothing depending on it starts")
}

// WaitTimeout bounds the Up's waits, so a check that never passes fails the
// Up at the operation's figure rather than at its context's deadline.
func TestWaitTimeoutBoundsTheWaits(t *testing.T) {
	p, m := mustParse(t, services), newManager()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := p.Converge(ctx, m, waiter{m: m, block: true}, cfg, newLocator().locate,
		ports.UpOptions{WaitTimeout: 20 * time.Millisecond})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestAnEnvSecretIsRefusedBeforeAnyCall(t *testing.T) {
	p, m := mustParse(t, services), newManager()
	err := p.Converge(context.Background(), m, waiter{m: m},
		ports.RuntimeConfig{Env: env, EnvFiles: map[string]string{"xray": "/run/secrets/xray.env"}},
		newLocator().locate, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the services xray take a secret as an environment variable")
	assert.Empty(t, m.calls)

	err = p.Converge(context.Background(), m, waiter{m: m}, ports.RuntimeConfig{}, newLocator().locate, ports.UpOptions{})
	require.Error(t, err, "a value nothing sets")
	assert.Contains(t, err.Error(), "DEMO_PARAM_CONFIG")
	assert.Empty(t, m.calls)
}

func TestAOneShotRunsItsProgramWithTheCallersArgv(t *testing.T) {
	p := mustParse(t, services+`  migrate:
    program: {image: xray, path: migrate}
    args: [up]
    environment: {MODE: normal}
    user: proxy
    oneshot: true
`)
	def, err := p.OneShot("migrate", env, newLocator().locate,
		ports.RunOptions{Argv: []string{"down", "1"}, Env: map[string]string{"MODE": "repair"}})
	require.NoError(t, err)
	assert.Equal(t, "/var/lib/payloads/xray/sha256:aa/migrate", def.Program)
	assert.Equal(t, "/var/lib/payloads/xray/sha256:aa", def.WorkingDir)
	assert.Equal(t, []string{"down", "1"}, def.Args)
	assert.Equal(t, map[string]string{"MODE": "repair"}, def.Environment)

	def, err = p.OneShot("killswitch", env, newLocator().locate, ports.RunOptions{Env: map[string]string{"X": "1"}})
	require.NoError(t, err, "any declared service may be run once")
	assert.Equal(t, map[string]string{"X": "1"}, def.Environment)

	// A value the caller replaces is not read, so it need not be set.
	repair := mustParse(t, services+`  repair:
    program: {image: xray, path: repair}
    environment: {MODE: "${DEMO_MODE}"}
    user: proxy
    oneshot: true
`)
	def, err = repair.OneShot("repair", env, newLocator().locate, ports.RunOptions{Env: map[string]string{"MODE": "repair"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"MODE": "repair"}, def.Environment)
	_, err = repair.OneShot("repair", env, newLocator().locate, ports.RunOptions{})
	require.Error(t, err, "a value the task reads is still refused unset")
	assert.Contains(t, err.Error(), "DEMO_MODE")

	_, err = p.OneShot("migrate", env, newLocator().locate, ports.RunOptions{Mounts: []ports.Mount{{Source: "/tmp/in"}}})
	require.ErrorIs(t, err, domain.ErrUnsupported)

	_, err = p.OneShot("ghost", env, newLocator().locate, ports.RunOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.CodeUsage, domain.AsError(err).Code)
}
