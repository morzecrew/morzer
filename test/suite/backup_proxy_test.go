package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0066: a target reached through proxies. What goes through the proxy is
// the adapter's (internal/adapters/target/s3); this is what the lifecycle
// records, resolves and refuses.

const (
	proxyOne = "socks5h://127.0.0.1:1080"
	proxyTwo = "http://127.0.0.1:8080"
	// proxyTLS is reached over TLS, its login inside it (RFC 0072).
	proxyTLS = "https://proxy.example.org:443"
)

// proxiedHarness is a harness whose targets answer s3:// as the fake does.
func proxiedHarness(t *testing.T) (*harness, *fakes.BackupTarget) {
	t.Helper()
	h := newHarness(t)
	fake := fakes.NewBackupTarget()
	fake.Scheme = "s3"
	h.Deps.Targets, h.Deps.Objects = fake, fake
	h.Backup.Root = filepath.Join(h.Root, "var", "backups")
	require.NoError(t, os.MkdirAll(h.Backup.Root, 0o700))
	h.install()
	return h, fake
}

// A target's proxies are recorded in order with their logins' names, listed,
// and handed to the adapter with each login read from its secret.
func TestATargetIsAddedWithItsProxies(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	require.NoError(t, h.Deps.Secrets.Set(ctx, "proxy_login", domain.NewSecret("relay:pw")))

	_, err := ops.TargetAdd(ctx, h.Deps, ops.TargetAddOptions{
		URL: "s3://fleet/backups", Proxies: []string{proxyOne, proxyTwo, proxyTLS}, ProxyCredentials: []string{"", "proxy_login", "proxy_login"},
	})
	require.NoError(t, err)

	saved, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.Len(t, saved.Backup.Targets, 1)
	assert.Equal(t, []string{proxyOne, proxyTwo, proxyTLS}, saved.Backup.Targets[0].Proxies)
	assert.Equal(t, []string{"", "proxy_login", "proxy_login"}, saved.Backup.Targets[0].ProxyCredentials)
	assert.Equal(t, []ports.ProxyRoute{
		{URL: proxyOne}, {URL: proxyTwo, Username: "relay", Password: "pw"}, {URL: proxyTLS, Username: "relay", Password: "pw"},
	}, fake.Routes, "the probe did not go through the proxies it was added with")

	statuses, err := ops.TargetList(ctx, h.Deps)
	require.NoError(t, err)
	assert.Equal(t, []string{proxyOne, proxyTwo, proxyTLS}, statuses[0].Proxies)
}

// A proxy is refused where it can't apply, and a target named on the command
// line takes --proxy only with --target (decisions 5, 6 and 9).
func TestAProxyIsRefusedWhereItCannotApply(t *testing.T) {
	ctx := context.Background()
	h, _ := proxiedHarness(t)
	for name, c := range map[string]struct {
		opts ops.TargetAddOptions
		want string
	}{
		"a file target":      {ops.TargetAddOptions{URL: "file:///srv/b", Proxies: []string{proxyOne}}, "only for s3://"},
		"a socks4 proxy":     {ops.TargetAddOptions{URL: "s3://fleet/a", Proxies: []string{"socks4://p.lan:1080"}}, "scheme"},
		"a login in the URL": {ops.TargetAddOptions{URL: "s3://fleet/b", Proxies: []string{"socks5h://u:p@127.0.0.1:1"}}, "login"},
		"two logins for one": {ops.TargetAddOptions{URL: "s3://fleet/c", Proxies: []string{proxyOne}, ProxyCredentials: []string{"a", "b"}}, "2 proxy logins for 1 proxies"},
		"a login not set":    {ops.TargetAddOptions{URL: "s3://fleet/d", Proxies: []string{proxyOne}, ProxyCredentials: []string{"absent"}}, "not set"},
	} {
		_, err := ops.TargetAdd(ctx, h.Deps, c.opts)
		require.Error(t, err, name)
		assert.Contains(t, domain.AsError(err).Message, c.want, name)
	}

	_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{Proxies: []string{proxyOne}})
	require.ErrorContains(t, err, "--proxy needs --target")
}

// On a machine with no secret store to hold a login, the --credentials-file
// document carries it for every --proxy (decision 11).
func TestACredentialsFileCarriesTheProxyLogin(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{
		URL: "s3://fleet/backups", Proxies: []string{proxyOne, proxyTwo},
		Credentials: ports.TargetCredentials{AccessKeyID: "AKIA", SecretAccessKey: "s", ProxyUsername: "relay", ProxyPassword: "pw"},
	})
	require.NoError(t, err)
	assert.Equal(t, []ports.ProxyRoute{
		{URL: proxyOne, Username: "relay", Password: "pw"}, {URL: proxyTwo, Username: "relay", Password: "pw"},
	}, fake.Routes)
}

// The sync fetch goes through sync.proxy, and the fleet row says which proxy
// carried it by position, never by address (decision 17).
func TestTheFleetRowSaysWhichProxyCarriedTheFetch(t *testing.T) {
	ctx := context.Background()
	r := newSyncRig(t)
	fake := fakes.NewBackupTarget()
	fake.Scheme = "s3"
	registry, err := target.NewRegistry(localdir.New(), fake)
	require.NoError(t, err)
	r.h.Deps.Targets, r.h.Deps.Objects = registry, registry
	r.write = func(t *testing.T, key string, data []byte) { fake.SetObject("bucket/sync/"+key, data) }
	r.inst.Sync.Target = "s3://bucket/sync"
	r.inst.Sync.Proxy = []string{proxyOne}
	r.inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + r.offsite}}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, r.inst))

	r.publish(t, 1, "parameters:\n  log_level: debug\n")
	r.syncOK(t)
	require.NotNil(t, r.state(t).LastFetch)
	assert.Equal(t, 1, r.state(t).LastFetch.Proxy)
	assert.Equal(t, []ports.ProxyRoute{{URL: proxyOne}}, fake.Routes)

	_, err = ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	row, body := publishedRow(t, r.offsite, installation(t, r.h))
	assert.Equal(t, domain.FleetSchemaVersion, row.Schema)
	require.NotNil(t, row.Sync)
	require.NotNil(t, row.Sync.LastFetch)
	assert.Equal(t, 1, row.Sync.LastFetch.Proxy)
	assert.NotContains(t, string(body), "127.0.0.1", "a proxy's address reached the row")
}

// A rebuilt machine reaches its targets as the lost one did (decision 1).
func TestTheExportCarriesTheProxies(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)

	require.NoError(t, origin.Deps.Secrets.Set(ctx, "proxy_login", domain.NewSecret("relay:pw")))
	inst, err := origin.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Backup.Targets = []domain.BackupTargetConfig{{
		URL: "s3://fleet/backups", Proxies: []string{proxyOne, proxyTwo}, ProxyCredentials: []string{"", "proxy_login"},
	}}
	inst.Sync = domain.SyncConfig{Target: "s3://fleet/sync", Proxy: []string{proxyOne}}
	require.NoError(t, origin.Deps.State.SaveInstallation(ctx, inst))

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err = ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)

	rebuilt := newMachine(t, t.TempDir())
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{SourcePath: exportPath, Export: export, IdentityFile: recoveryPath})
	require.NoError(t, err)
	imported, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.Len(t, imported.Backup.Targets, 1)
	assert.Equal(t, []string{proxyOne, proxyTwo}, imported.Backup.Targets[0].Proxies,
		"the rebuilt machine would reach the store directly")
	assert.Equal(t, []string{"", "proxy_login"}, imported.Backup.Targets[0].ProxyCredentials)
	assert.Equal(t, []string{proxyOne}, imported.Sync.Proxy)

	// The login came with the export, so the rebuilt machine reaches the
	// target through the same proxies, logged in.
	fake := fakes.NewBackupTarget()
	fake.Scheme = "s3"
	rebuilt.Deps.Targets, rebuilt.Deps.Objects = fake, fake
	_, err = ops.ListRemote(ctx, rebuilt.Deps, ops.TargetOptions{URL: "s3://fleet/backups"})
	require.NoError(t, err)
	assert.Equal(t, []ports.ProxyRoute{{URL: proxyOne}, {URL: proxyTwo, Username: "relay", Password: "pw"}}, fake.Routes)
}

// Decision 8: a configured target's proxies are its route whatever supplies
// its credentials, and a target that names proxies is never read without them.
func TestAConfiguredTargetIsNeverReadWithoutItsProxies(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	require.NoError(t, h.Deps.Secrets.Set(ctx, "proxy_login", domain.NewSecret("relay:pw")))
	configure := func(cfg domain.BackupTargetConfig) {
		inst, err := h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		inst.Backup.Targets = []domain.BackupTargetConfig{cfg}
		require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
		fake.Routes, fake.Credentials = nil, ports.TargetCredentials{}
	}
	file := ports.TargetCredentials{AccessKeyID: "AKIA", SecretAccessKey: "s"}

	t.Run("a credentials file replaces the credentials and keeps the route", func(t *testing.T) {
		configure(domain.BackupTargetConfig{URL: "s3://fleet/backups", Proxies: []string{proxyOne, proxyTwo},
			ProxyCredentials: []string{"", "proxy_login"}})
		_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{URL: "s3://fleet/backups", Credentials: file})
		require.NoError(t, err)
		assert.Equal(t, []ports.ProxyRoute{{URL: proxyOne}, {URL: proxyTwo, Username: "relay", Password: "pw"}}, fake.Routes,
			"the configured target was read without its proxies")
	})

	t.Run("a proxy login in the file replaces the configured ones", func(t *testing.T) {
		configure(domain.BackupTargetConfig{URL: "s3://fleet/backups", Proxies: []string{proxyOne},
			ProxyCredentials: []string{"absent_login"}})
		withLogin := file
		withLogin.ProxyUsername, withLogin.ProxyPassword = "rebuilt", "pw2"
		_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{URL: "s3://fleet/backups", Credentials: withLogin})
		require.NoError(t, err)
		assert.Equal(t, []ports.ProxyRoute{{URL: proxyOne, Username: "rebuilt", Password: "pw2"}}, fake.Routes)
	})

	t.Run("a target that cannot be resolved is refused, not read direct", func(t *testing.T) {
		configure(domain.BackupTargetConfig{URL: "s3://fleet/backups", Proxies: []string{proxyOne},
			ProxyCredentials: []string{"absent_login"}})
		_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{URL: "s3://fleet/backups"})
		require.Error(t, err, "the configured target was read without its proxies")
		assert.Nil(t, fake.Routes)

		// A route named on the command line is a route: it replaces the
		// configured one, which then need not resolve.
		_, err = ops.ListRemote(ctx, h.Deps, ops.TargetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}})
		require.NoError(t, err)
		assert.Equal(t, []ports.ProxyRoute{{URL: proxyTwo}}, fake.Routes)
	})

	t.Run("--proxy replaces the route and keeps the stored credentials", func(t *testing.T) {
		require.NoError(t, h.Deps.Secrets.Set(ctx, "fleet_s3",
			domain.NewSecret("access_key_id: AKIASTORED\nsecret_access_key: stored\n")))
		configure(domain.BackupTargetConfig{URL: "s3://fleet/backups", Credentials: "fleet_s3",
			Proxies: []string{proxyOne}, ProxyCredentials: []string{"absent_login"}})
		_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}})
		require.NoError(t, err)
		assert.Equal(t, []ports.ProxyRoute{{URL: proxyTwo}}, fake.Routes)
		assert.Equal(t, "AKIASTORED", fake.Credentials.AccessKeyID, "the named route dropped the target's stored credentials")
	})
}

// An installation that is there and cannot be read leaves its targets' proxies
// unknown, so an s3 target named with --target is refused unless --proxy names
// a route (decision 24). A machine with no installation has none to lose.
func TestAnUnreadableInstallationLeavesNoTargetReadDirect(t *testing.T) {
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	require.NoError(t, os.WriteFile(h.Paths.InstallationState(), []byte("{not: [json"), 0o600))
	file := ports.TargetCredentials{AccessKeyID: "AKIA", SecretAccessKey: "s"}

	// `fleet list --target` reads the target and nothing of the installation.
	for name, opts := range map[string]ops.TargetOptions{
		"its stored credentials": {URL: "s3://fleet/backups"},
		"a credentials file":     {URL: "s3://fleet/backups", Credentials: file},
	} {
		t.Run(name, func(t *testing.T) {
			fake.Routes = []ports.ProxyRoute{{URL: "untouched"}}
			_, err := ops.FleetList(ctx, h.Deps, ops.FleetListOptions{TargetOptions: opts})
			require.Error(t, err, "an s3 target was read with its proxies unknown")
			assert.Contains(t, domain.AsError(err).Hint, "--proxy")
			assert.Equal(t, []ports.ProxyRoute{{URL: "untouched"}}, fake.Routes, "the target was dialled")
		})
	}
	t.Run("a route named with --proxy", func(t *testing.T) {
		_, err := ops.FleetList(ctx, h.Deps, ops.FleetListOptions{TargetOptions: ops.TargetOptions{
			URL: "s3://fleet/backups", Credentials: file, Proxies: []string{proxyOne}}})
		require.NoError(t, err)
		assert.Equal(t, []ports.ProxyRoute{{URL: proxyOne}}, fake.Routes)
	})

	t.Run("a machine with no installation", func(t *testing.T) {
		bare := newMachine(t, t.TempDir())
		store := fakes.NewBackupTarget()
		store.Scheme = "s3"
		bare.Deps.Targets, bare.Deps.Objects = store, store
		_, err := ops.ListRemote(ctx, bare.Deps, ops.TargetOptions{URL: "s3://fleet/backups", Credentials: file})
		require.NoError(t, err)
		assert.Empty(t, store.Routes)
	})
}

// targetToReroute is a proxied harness with two s3 targets: the first added
// with credentials, --prefix-only and a proxy with its login, the second direct.
func targetToReroute(t *testing.T) (*harness, *fakes.BackupTarget) {
	t.Helper()
	ctx := context.Background()
	h, fake := proxiedHarness(t)
	require.NoError(t, h.Deps.Secrets.Set(ctx, "proxy_login", domain.NewSecret("relay:pw")))
	require.NoError(t, h.Deps.Secrets.Set(ctx, "fleet_s3",
		domain.NewSecret("access_key_id: AKIASTORED\nsecret_access_key: stored\n")))
	for _, opts := range []ops.TargetAddOptions{
		{URL: "s3://fleet/backups", Credentials: "fleet_s3", PrefixOnly: true,
			Proxies: []string{proxyOne}, ProxyCredentials: []string{"proxy_login"}},
		{URL: "s3://fleet/other"},
	} {
		_, err := ops.TargetAdd(ctx, h.Deps, opts)
		require.NoError(t, err)
	}
	return h, fake
}

func savedTargets(t *testing.T, h *harness) []domain.BackupTargetConfig {
	t.Helper()
	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	return inst.Backup.Targets
}

// `backup target set` replaces a target's proxies and their logins after
// reaching it through them, and keeps everything else it was added with. The
// URL is matched as add and remove match it, by canonical form.
func TestTargetSetReplacesTheProxiesAndKeepsTheRest(t *testing.T) {
	ctx := context.Background()
	h, fake := targetToReroute(t)
	before := savedTargets(t, h)

	_, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{
		URL: "s3://fleet/backups/", Proxies: []string{proxyTwo, proxyTLS}, ProxyCredentials: []string{"", "proxy_login"},
	})
	require.NoError(t, err)
	assert.Equal(t, []ports.ProxyRoute{{URL: proxyTwo}, {URL: proxyTLS, Username: "relay", Password: "pw"}}, fake.Routes,
		"the target was not reached through its new proxies before they were recorded")
	assert.Equal(t, "AKIASTORED", fake.Credentials.AccessKeyID, "the probe dropped the target's credentials")

	want := before[0]
	want.Proxies, want.ProxyCredentials = []string{proxyTwo, proxyTLS}, []string{"", "proxy_login"}
	assert.Equal(t, []domain.BackupTargetConfig{want, before[1]}, savedTargets(t, h))
}

// --no-proxy forgets the proxies and their logins, and the target is reached
// without them before that is recorded. Not "directly": a target with no
// proxies of its own follows HTTPS_PROXY (RFC 0072 decision 11), so the
// summary says no more than that.
func TestTargetSetWithNoProxyDropsTheProxies(t *testing.T) {
	ctx := context.Background()
	h, fake := targetToReroute(t)
	before := savedTargets(t, h)

	result, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{URL: "s3://fleet/backups", NoProxy: true})
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "now reached without a proxy of its own")
	assert.NotContains(t, result.Summary, "directly", "the summary promises a route HTTPS_PROXY can override")
	assert.Empty(t, fake.Routes, "the target was probed through a proxy it no longer names")

	after := savedTargets(t, h)
	assert.Empty(t, after[0].Proxies)
	assert.Empty(t, after[0].ProxyCredentials)
	want := before[0]
	want.Proxies, want.ProxyCredentials = after[0].Proxies, after[0].ProxyCredentials
	assert.Equal(t, []domain.BackupTargetConfig{want, before[1]}, after)
}

// A new route that does not answer is refused at the probe, and the old one is
// still the one recorded.
func TestTargetSetThatDoesNotAnswerWritesNothing(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		ctx := context.Background()
		h, fake := targetToReroute(t)
		before := savedTargets(t, h)
		fake.FailWith = errors.New("the proxy refused the tunnel")

		_, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{
			Options: ops.Options{DryRun: dryRun}, URL: "s3://fleet/backups", Proxies: []string{proxyTwo},
		})
		require.Error(t, err, "dry run: %v", dryRun)
		assert.Contains(t, domain.AsError(err).Message, "does not answer", "dry run: %v: it failed somewhere other than the probe", dryRun)
		assert.Contains(t, domain.AsError(err).Hint, "old proxy settings are still in force", "dry run: %v", dryRun)
		assert.Equal(t, before, savedTargets(t, h), "dry run: %v", dryRun)
	}
}

// A dry run reaches the target through the new route and records nothing.
func TestTargetSetDryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	h, fake := targetToReroute(t)
	before := savedTargets(t, h)

	result, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{
		Options: ops.Options{DryRun: true}, URL: "s3://fleet/backups", Proxies: []string{proxyTwo},
	})
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "would be reached through "+proxyTwo)
	assert.Equal(t, []ports.ProxyRoute{{URL: proxyTwo}}, fake.Routes)
	assert.Equal(t, before, savedTargets(t, h))
}

// What add refuses in a route, set refuses, and so an unknown URL, a request
// that changes nothing, and --no-proxy beside --proxy; none of them writes.
func TestTargetSetRefusesWhatAddRefuses(t *testing.T) {
	ctx := context.Background()
	h, _ := targetToReroute(t)
	before := savedTargets(t, h)
	for name, c := range map[string]struct {
		opts ops.TargetSetOptions
		want string
	}{
		"an unknown URL":            {ops.TargetSetOptions{URL: "s3://fleet/elsewhere", Proxies: []string{proxyTwo}}, "is not a backup target"},
		"a URL that does not parse": {ops.TargetSetOptions{URL: "fleet/backups", Proxies: []string{proxyTwo}}, "is not a backup target URL"},
		"a login in an https proxy": {ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{"https://relay@proxy.example.org:443"}}, "carries a login"},
		"a socks4 proxy":            {ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{"socks4://p.lan:1080"}}, "scheme"},
		"a login not set":           {ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}, ProxyCredentials: []string{"absent"}}, "not set"},
		"two logins for one":        {ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}, ProxyCredentials: []string{"a", "b"}}, "2 proxy logins for 1 proxies"},
		"logins for no proxy":       {ops.TargetSetOptions{URL: "s3://fleet/backups", ProxyCredentials: []string{"proxy_login"}}, "logins for no proxy"},
		"--no-proxy and --proxy":    {ops.TargetSetOptions{URL: "s3://fleet/backups", NoProxy: true, Proxies: []string{proxyTwo}}, "--no-proxy is refused beside"},
		"--no-proxy and a login":    {ops.TargetSetOptions{URL: "s3://fleet/backups", NoProxy: true, ProxyCredentials: []string{"proxy_login"}}, "--no-proxy is refused beside"},
		"nothing to change":         {ops.TargetSetOptions{URL: "s3://fleet/backups"}, "nothing to change"},
	} {
		_, err := ops.TargetSet(ctx, h.Deps, c.opts)
		require.Error(t, err, name)
		assert.Contains(t, domain.AsError(err).Message, c.want, name)
		// --no-proxy leaves the target to HTTPS_PROXY where it is set (RFC
		// 0072 decision 11), so no remedy may call that route direct.
		assert.NotContains(t, domain.AsError(err).Hint, "directly", name)
		assert.Equal(t, before, savedTargets(t, h), name)
	}

	_, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{URL: "s3://fleet/elsewhere", NoProxy: true})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "backup target list", "the unknown URL's refusal lost remove's hint")
}

// The target set keeps its members, so the units, which read only whether
// there is a target, are left as they are: a reconciliation here would have
// installed the fleet timer this machine's units lack.
func TestTargetSetLeavesTheUnitsAlone(t *testing.T) {
	ctx := context.Background()
	h, _ := targetToReroute(t)
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))
	require.NotContains(t, h.Supervisor.Installed, "demo-fleet.timer")

	_, err = ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}})
	require.NoError(t, err)
	assert.NotContains(t, h.Supervisor.Installed, "demo-fleet.timer", "target set reconciled the units")
}

// The installation is read again inside the lock: what changed after the first
// read is kept, and a target removed meanwhile is refused rather than restored.
func TestTargetSetRereadsTheInstallationInsideTheLock(t *testing.T) {
	meanwhile := func(t *testing.T, h *harness, change func(*domain.Installation)) {
		h.Locker.BeforeAcquire = func() {
			h.Locker.BeforeAcquire = nil
			ctx := context.Background()
			inst, err := h.Deps.State.LoadInstallation(ctx)
			require.NoError(t, err)
			change(&inst)
			require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
		}
	}

	t.Run("a target added meanwhile is kept", func(t *testing.T) {
		ctx := context.Background()
		h, _ := targetToReroute(t)
		meanwhile(t, h, func(inst *domain.Installation) {
			inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: "s3://fleet/third"})
		})
		_, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}})
		require.NoError(t, err)
		after := savedTargets(t, h)
		require.Len(t, after, 3, "the target added meanwhile was lost")
		assert.Equal(t, []string{proxyTwo}, after[0].Proxies)
	})

	t.Run("the target removed meanwhile is refused", func(t *testing.T) {
		ctx := context.Background()
		h, _ := targetToReroute(t)
		meanwhile(t, h, func(inst *domain.Installation) { inst.Backup.Targets = inst.Backup.Targets[1:] })
		_, err := ops.TargetSet(ctx, h.Deps, ops.TargetSetOptions{URL: "s3://fleet/backups", Proxies: []string{proxyTwo}})
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "is not a backup target")
		after := savedTargets(t, h)
		require.Len(t, after, 1)
		assert.Equal(t, "s3://fleet/other", after[0].URL, "the removed target came back")
	})
}
