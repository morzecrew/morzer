package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// A summary that finds another installation under the name connects to it, as a
// status does: a log read next is asked of the runtime it runs on, not of the one
// before's. No docker is on the PATH, so a read asked of compose says so, and one asked
// of quadlet, which finds no unit here, has no lines.
func TestALogIsReadFromTheInstallationASummaryFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // quadlet's units are under it
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	paths := domain.PathsUnder(app.Flags.root, "demo")
	store := state.New(paths)
	initialised := func(runtime, bundle string) {
		rel, err := release.Load(filepath.Join("..", "..", "testdata", bundle))
		require.NoError(t, err)
		require.NoError(t, store.SaveInstallation(t.Context(), domain.Installation{Product: "demo", ID: "inst_" + runtime, Runtime: runtime}))
		require.NoError(t, store.SetCurrentRelease(t.Context(), domain.ReleaseRecord{
			SchemaVersion: domain.InstallationSchemaVersion, Name: rel.Name(), Version: rel.Version(), Digest: rel.Digest, Root: rel.Root}))
	}
	reads := newConsoleScopes(app).reads()

	initialised("compose", "bundle")
	_, err := reads.Logs(t.Context(), "demo", "")
	require.ErrorContains(t, err, "docker")
	initialised("quadlet", "bundle-quadlet")
	s, err := reads.Summary(t.Context(), "demo")
	require.NoError(t, err)
	assert.Equal(t, "inst_quadlet", s.InstallationID)
	_, err = reads.Logs(t.Context(), "demo", "")
	assert.NoError(t, err)
}

// Config's values are read from files: with no docker on the PATH they are there, the
// release's parameters and what each setting takes, and with no release the settings
// still are, with why the parameters are not (spec 0087 row 19).
func TestConfigsValuesAskNoRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	store := state.New(domain.PathsUnder(app.Flags.root, "demo"))
	require.NoError(t, store.SaveInstallation(t.Context(), domain.Installation{Product: "demo", ID: "inst_demo", Runtime: "compose",
		Update: domain.UpdateConfig{Check: true}}))
	reads := newConsoleScopes(app).reads()

	c, err := reads.Config(t.Context(), "demo")
	require.NoError(t, err)
	require.ErrorContains(t, c.ParametersErr, "no release is installed")
	check := func() ops.SettingEntry {
		i := slices.IndexFunc(c.Settings.Settings, func(e ops.SettingEntry) bool { return e.Name == "update.check" })
		require.GreaterOrEqual(t, i, 0)
		return c.Settings.Settings[i]
	}
	assert.True(t, check().Set)
	assert.Equal(t, "true", check().Value)
	_, err = reads.Drift(t.Context(), "demo")
	require.Error(t, err, "nothing renders a file")

	rel, err := release.Load(filepath.Join("..", "..", "testdata", "bundle"))
	require.NoError(t, err)
	require.NoError(t, store.SetCurrentRelease(t.Context(), domain.ReleaseRecord{
		SchemaVersion: domain.InstallationSchemaVersion, Name: rel.Name(), Version: rel.Version(), Digest: rel.Digest, Root: rel.Root}))
	c, err = reads.Config(t.Context(), "demo")
	require.NoError(t, err)
	require.NoError(t, c.ParametersErr)
	assert.Equal(t, rel.Version().String(), c.Parameters.Release)
	assert.Len(t, c.Parameters.Parameters, len(rel.Manifest.Parameters))
	assert.NotEmpty(t, c.Parameters.Parameters)

	line := "morzer --root=" + app.Flags.root + " --product=demo config"
	assert.Equal(t, line, c.Command)
	uid, can := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, can })
	effectiveUID, writable = func() int { return 1000 }, func(string) bool { return false }
	c, err = reads.Config(t.Context(), "demo")
	require.NoError(t, err)
	assert.Equal(t, "sudo "+line, c.Command, "where this user cannot write its state")
}

// config set and unset are made for one value the installation declares now (spec 0087
// row 24): never for what decides whom this machine trusts (row 25), nor for a value of
// many lines; and one that changed since its review voids it.
func TestAConfigChangeIsMadeOfWhatIsDeclared(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	store := state.New(domain.PathsUnder(app.Flags.root, "demo"))
	inst := domain.Installation{Product: "demo", ID: "inst_demo", Runtime: "compose"}
	require.NoError(t, store.SaveInstallation(t.Context(), inst))
	bundle := filepath.Join(t.TempDir(), "bundle")
	require.NoError(t, os.CopyFS(bundle, os.DirFS(filepath.Join("..", "..", "testdata", "bundle"))))
	manifest, err := os.ReadFile(filepath.Join(bundle, "manifest.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "manifest.yaml"),
		[]byte(strings.NewReplacer("\nparameters:\n", "\nparameters:\n  rules:\n    type: text\n    default: \"\"\n",
			`min_manager_version: "0.0.0"`, `min_manager_version: "0.15.0"`).Replace(string(manifest))), 0o600))
	rel, err := release.Load(bundle)
	require.NoError(t, err)
	require.NoError(t, store.SetCurrentRelease(t.Context(), domain.ReleaseRecord{
		SchemaVersion: domain.InstallationSchemaVersion, Name: rel.Name(), Version: rel.Version(), Digest: rel.Digest, Root: rel.Root}))
	c := newConsoleScopes(app)
	scope := []string{"--product=demo"}
	made := func(change tty.ConfigChange) (tty.ConsoleAction, error) {
		_, a, err := c.offered(t.Context(), "demo", scope, tty.ConsoleAction{Args: []string{"remove", "--force"}, Change: &change})
		return a, err
	}

	for name, tc := range map[string]struct {
		change tty.ConfigChange
		args   []string
		old    string
		does   string
	}{
		"a parameter":            {tty.ConfigChange{Name: "http_port", Value: "-1; id"}, []string{"config", "set", "--", "http_port=-1; id"}, "18080", "records it and re-creates app"},
		"a setting":              {tty.ConfigChange{Name: "update.check", Value: "true", Old: "made up"}, []string{"config", "set", "--", "update.check=true"}, "false", "records it; no service is touched"},
		"one that re-creates":    {tty.ConfigChange{Name: "installation.domains", Value: "a.example"}, []string{"config", "set", "--", "installation.domains=a.example"}, "", "records it and re-creates every running service"},
		"a reset":                {tty.ConfigChange{Name: "log_level", Value: "x", Unset: true}, []string{"config", "unset", "--", "log_level"}, "info", "records it and re-creates app"},
		"a reset of many lines":  {tty.ConfigChange{Name: "rules", Unset: true}, []string{"config", "unset", "--", "rules"}, "", "records it; it takes effect on the next apply"},
		"the authority's target": {tty.ConfigChange{Name: "sync.target", Value: "s3://acme"}, []string{"config", "set", "--", "sync.target=s3://acme"}, "", "records it; no service is touched"},
	} {
		t.Run(name, func(t *testing.T) {
			a, err := made(tc.change)
			require.NoError(t, err)
			assert.Equal(t, tc.args, a.Args, "its own, whatever the action named")
			assert.Equal(t, commandLine(scope, tc.args), a.Line)
			assert.Equal(t, tc.old, a.Change.Old, "as it is read now")
			assert.False(t, a.Change.WasSet)
			assert.Equal(t, tc.does, a.Does)
			assert.Equal(t, tc.change.Unset, a.Change.Value == "", "a reset is to no value")
		})
	}
	for name, tc := range map[string]struct {
		change tty.ConfigChange
		why    string
	}{
		"the authority's keys":       {tty.ConfigChange{Name: "sync.authority", Value: "RWQ"}, "decides whom this machine trusts"},
		"whether a signature counts": {tty.ConfigChange{Name: "release.require_signature", Unset: true}, "decides whom this machine trusts"},
		"many lines":                 {tty.ConfigChange{Name: "rules", Value: "a"}, "so it is changed in an editor"},
		"a line break":               {tty.ConfigChange{Name: "http_port", Value: "1\n2"}, "so it is changed in an editor"},
		"a name not declared":        {tty.ConfigChange{Name: "nosuch", Value: "1"}, "nosuch"},
		"a setting there is not":     {tty.ConfigChange{Name: "update.chanel", Value: "1"}, "update.chanel"},
		"two at once":                {tty.ConfigChange{Name: "http_port=1 log_level", Value: "debug"}, "http_port=1 log_level"},
	} {
		t.Run("not "+name, func(t *testing.T) {
			a, err := made(tc.change)
			assert.ErrorContains(t, err, tc.why)
			assert.Empty(t, a.Args)
		})
	}

	// Every setting is either made a change of, to be reviewed, or refused and only
	// copied, and the refused are the two that decide whom this machine trusts.
	var copied []string
	for _, name := range ops.SettingNames() {
		if a, err := made(tty.ConfigChange{Name: name, Value: "x"}); err != nil {
			assert.ErrorContains(t, err, "decides whom this machine trusts")
			copied = append(copied, name)
		} else {
			assert.Equal(t, []string{"config", "set", "--", name + "=x"}, a.Args)
		}
	}
	assert.Equal(t, []string{"release.require_signature", "sync.authority"}, copied)

	change := tty.ConfigChange{Name: "http_port", Value: "8443"}
	status, reviewed, err := c.offered(t.Context(), "demo", scope, tty.ConsoleAction{Change: &change})
	require.NoError(t, err)
	review := tty.ConsoleReview{Action: reviewed, Identity: identityOf(status)}
	require.NoError(t, voided(review, status, reviewed))
	inst.Parameters = map[string]string{"http_port": "9000"}
	require.NoError(t, store.SaveInstallation(t.Context(), inst))
	status, now, err := c.offered(t.Context(), "demo", scope, reviewed)
	require.NoError(t, err)
	assert.EqualError(t, voided(review, status, now), "not run: http_port changed since the review")
	assert.True(t, now.Change.WasSet)
	inst.Update.Check = true
	require.NoError(t, store.SaveInstallation(t.Context(), inst))
	a, err := made(tty.ConfigChange{Name: "update.check", Value: "false"})
	require.NoError(t, err)
	assert.True(t, a.Change.WasSet)
}
