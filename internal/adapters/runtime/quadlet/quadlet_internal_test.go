package quadlet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// bundleOf writes files under product and returns the configuration naming
// them.
func bundleOf(t *testing.T, product string, files map[string]string) ports.RuntimeConfig {
	t.Helper()
	dir := t.TempDir()
	cfg := ports.RuntimeConfig{Product: product, WorkingDir: dir}
	for name, text := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		cfg.Files = append(cfg.Files, path)
	}
	return cfg
}

const web = "[Container]\nImage=docker.io/library/busybox:1.36\n"

// Every name carries the product, so two installations' units, containers,
// volumes and networks cannot meet (.telltale/logs/quadlet-adapter.md, Q1).
func TestAQuadletFileNamesItsProduct(t *testing.T) {
	_, err := checkBundle(bundleOf(t, "demo", map[string]string{"web.container": web}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `does not start with "demo-"`)

	_, err = checkBundle(bundleOf(t, "demo", map[string]string{"demo-.container": web}))
	require.Error(t, err, "a prefix with no service name names nothing")

	b, err := checkBundle(bundleOf(t, "demo", map[string]string{"demo-web.container": web}))
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, b.started(), "the service is the name without the prefix")
}

func TestOnlyContainersVolumesAndNetworksAreCarried(t *testing.T) {
	for _, kind := range []string{"pod", "kube", "image", "build"} {
		_, err := checkBundle(bundleOf(t, "demo", map[string]string{
			"demo-web.container": web, "demo-x." + kind: "[X]\n",
		}))
		require.Error(t, err, kind)
		assert.Contains(t, err.Error(), "."+kind)
	}
}

// What the adapter cannot run as the vendor wrote it is refused, never
// rewritten.
func TestAUnitTheAdapterCannotRunAsWrittenIsRefused(t *testing.T) {
	cases := map[string]struct{ text, says string }{
		"an [Install] section":      {web + "[Install]\nWantedBy=default.target\n", "[Install]"},
		"an anonymous volume":       {web + "Volume=/data\n", "anonymous volume"},
		"a relative bind":           {web + "Volume=./data:/data\n", "relative path"},
		"another's named volume":    {web + "Volume=shared:/data\n", `does not start with "demo-"`},
		"a volume file not shipped": {web + "Volume=demo-gone.volume:/data\n", "not a file of the bundle"},
		"another's network":         {web + "Network=shared\n", `does not start with "demo-"`},
		"a container name":          {web + "ContainerName=web\n", "ContainerName=web"},
		"a pod":                     {web + "Pod=demo-p.pod\n", "pod"},
		"a relative env file":       {web + "EnvironmentFile=app.env\n", "resolves against"},
		// Quadlet joins it onto the unit directory before systemd expands
		// it (measured on Podman 6.1.1).
		"an env file under a variable":   {web + "EnvironmentFile=${DEMO_RELEASE_DIR}/app.env\n", "resolves against"},
		"a container name specifier":     {web + "ContainerName=demo-%N\n", "systemd expands"},
		"a container name variable":      {web + "ContainerName=demo-$X\n", "systemd expands"},
		"a mount the manager cannot see": {web + "Mount=type=volume,source=demo-data,target=/m\n", "Mount="},
		"a variable naming a volume":     {web + "Volume=${DEMO_PARAM_DATA}:/data\n", "not a path once its values are set"},
		// systemd expands it to a unit name, which Podman then creates
		// as a named volume the files do not name (RFC 0063, #463).
		"a specifier naming a volume": {web + "Volume=%N:/data\n", "expands to a name"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := checkBundle(bundleOf(t, "demo", map[string]string{"demo-web.container": c.text}))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.says)
		})
	}
}

func TestWhatTheAdapterCanRunIsAccepted(t *testing.T) {
	_, err := checkBundle(bundleOf(t, "demo", map[string]string{
		"demo-web.container": web + "Volume=demo-data.volume:/data\nVolume=${DEMO_SECRETS_DIR}/t:/run/t:ro\n" +
			"Volume=%h/conf:/etc/app:ro\nVolume=%t/sock:/run/sock\n" +
			"Volume=demo-cache:/cache\nNetwork=demo-net.network\nContainerName=demo-web-1\n" +
			"Mount=type=tmpfs,target=/scratch\n",
		"demo-data.volume": "[Volume]\n",
		"demo-net.network": "[Network]\n",
	}))
	assert.NoError(t, err)
}

// A variable that sets a path is a bind, which systemd expands at start; one
// whose value is not a path would make a named volume no file declares.
func TestAVolumeUnderAVariableIsAPathOnceSet(t *testing.T) {
	cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web + "Volume=${DEMO_PARAM_DATA}:/data\n"})
	cfg.Env = map[string]string{"DEMO_PARAM_DATA": "/srv/data"}
	_, err := checkBundle(cfg)
	assert.NoError(t, err)
	cfg.Env["DEMO_PARAM_DATA"] = "demo-data"
	_, err = checkBundle(cfg)
	assert.ErrorContains(t, err, "not a path once its values are set")
}

// Podman applies --env after --env-file whatever their order, and Quadlet
// makes the first of Environment= and the second of EnvironmentFile=, so a
// unit's own entry for a variable an env secret delivers would win silently
// (#464). Each spelling systemd takes.
func TestAUnitThatShadowsAnEnvSecretIsRefused(t *testing.T) {
	for _, line := range []string{"Environment=PW=x", `Environment="OTHER=1 2" PW=x`, "Environment='PW=x y'"} {
		cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web + line + "\n"})
		cfg.EnvFiles = map[string]string{"web": "/run/demo/env/web.env"}
		cfg.EnvFileVariables = map[string][]string{"web": {"PW"}}
		_, err := checkBundle(cfg)
		assert.ErrorContains(t, err, "PW", line)
	}
	reset := bundleOf(t, "demo", map[string]string{"demo-web.container": web + "Environment=PW=x\nEnvironment=\n"})
	reset.EnvFiles = map[string]string{"web": "/run/demo/env/web.env"}
	reset.EnvFileVariables = map[string][]string{"web": {"PW"}}
	_, err := checkBundle(reset)
	assert.NoError(t, err, "an empty Environment= resets the list, so PW is no longer set")

	cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web + "Environment=PWD=/\n"})
	cfg.EnvFiles = map[string]string{"web": "/run/demo/env/web.env"}
	cfg.EnvFileVariables = map[string][]string{"web": {"PW"}}
	_, err = checkBundle(cfg)
	assert.NoError(t, err, "a variable the env file does not set")

	got, err := (&Runtime{}).ReadBundle("demo", cfg.WorkingDir, []string{"demo-web.container"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"web": {"PWD"}}, got.Environment)
}

// A volume or network unit's name, and a container's, can coincide:
// both files would generate demo-data-volume.service.
func TestTwoFilesGeneratingOneUnitAreRefused(t *testing.T) {
	_, err := checkBundle(bundleOf(t, "demo", map[string]string{
		"demo-web.container":         web,
		"demo-data-volume.container": web,
		"demo-data.volume":           "[Volume]\n",
	}))
	assert.ErrorContains(t, err, "generates the unit demo-data-volume.service")
}

func TestOptionsAndProfilesAreRefused(t *testing.T) {
	cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web})
	cfg.Options = map[string]string{"project": "x"}
	_, err := checkBundle(cfg)
	assert.ErrorContains(t, err, "takes no options")

	cfg.Options, cfg.Profiles = nil, []string{"tools"}
	_, err = checkBundle(cfg)
	assert.ErrorContains(t, err, "no service profiles")
}

// A one-shot is a container Up never starts (Q2), and still a service.
func TestAOneShotIsDefinedAndNotStarted(t *testing.T) {
	b, err := checkBundle(bundleOf(t, "demo", map[string]string{
		"demo-web.container":     web,
		"demo-migrate.container": web + "\n[Service]\nType=oneshot\n",
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, b.started())
	assert.NoError(t, b.defines([]string{"migrate"}))
	assert.Error(t, b.defines([]string{"vpn"}))
}

func TestAUnitIsReadAsSystemdReadsIt(t *testing.T) {
	entries, err := parseUnit("x", []byte("# comment\n; also\n[Container]\nExec=sh -c \\\n  \"echo hi\"\nEnvironment=A=1\nEnvironment=B=2\n"))
	require.NoError(t, err)
	u := unitFile{entries: entries}
	assert.Equal(t, []string{"A=1", "B=2"}, u.values("Container", "Environment"), "a key may repeat")
	exec, _ := u.last("Container", "Exec")
	assert.Equal(t, `sh -c    "echo hi"`, exec, "a trailing backslash continues the line")

	_, err = parseUnit("x", []byte("Image=x\n"))
	assert.ErrorContains(t, err, "before any section")

	entries, err = parseUnit("x", []byte("[Container]\nExec=sh \\\n# a comment\n  -c true\n"))
	require.NoError(t, err, "a comment inside a continuation is skipped, as systemd skips it")
	exec, _ = (unitFile{entries: entries}).last("Container", "Exec")
	assert.Equal(t, "sh    -c true", exec)
}

// systemd reads the parameter file at every start (RFC 0023 row 29, measured),
// and a value is quoted so it arrives as it was set. Measured on systemd 261:
// a value with a space, a quote, a backslash, a dollar and a percent sign came
// back unchanged in the container.
func TestTheParameterFileCarriesEachValueAsItWasSet(t *testing.T) {
	data, err := environmentFile(map[string]string{
		"B": `q"uote and back\slash`, "A": "has space and $dollar and %pct",
	})
	require.NoError(t, err)
	assert.Equal(t, "A=\"has space and \\$dollar and %pct\"\nB=\"q\\\"uote and back\\\\slash\"\n", string(data))

	_, err = environmentFile(map[string]string{"C": "two\nlines"})
	assert.ErrorContains(t, err, "line break")
}

// The parameter file is referenced without the `-`, so a unit started before
// the manager rendered it fails rather than running on empty values (row 21).
func TestTheDropInNamesTheParameterCopyWithoutTheDash(t *testing.T) {
	got := string(dropInFor(unitFile{kind: kindContainer}, "/run/user/1/x/parameters.env", "abc", ""))
	assert.Contains(t, got, "\nEnvironmentFile=/run/user/1/x/parameters.env\n")
	assert.NotContains(t, got, "EnvironmentFile=-")
	assert.Contains(t, got, "Label="+definitionLabel+"=abc")
}

// A container whose service takes a secret as a variable gets the env file
// under [Container], where Podman passes it to the container, and a value is
// written as it is: Podman takes the rest of the line literally (RFC 0064).
func TestTheDropInNamesTheEnvFileOfAServiceThatTakesOne(t *testing.T) {
	got := string(dropInFor(unitFile{kind: kindContainer}, "/run/user/1/x/parameters.env", "abc", "/run/demo/env/app.env"))
	container, _, _ := strings.Cut(got, "[Service]")
	assert.Contains(t, container, "\nEnvironmentFile=/run/demo/env/app.env\n")
	assert.NotContains(t, string(dropInFor(unitFile{kind: kindContainer}, "/p.env", "abc", "")), "app.env")
	assert.Equal(t, `PW=a$HOME'b"c\d`, (&Runtime{}).EnvFileLine("PW", `a$HOME'b"c\d`))
}

// A unit runs Podman with the user's manager's environment, so every drop-in,
// a one-shot copy's included, unsets what would send that Podman elsewhere
// (RFC 0023 row 61).
func TestEveryUnitRunsPodmanHere(t *testing.T) {
	const unset = "\nUnsetEnvironment=CONTAINER_HOST CONTAINER_CONNECTION\n"
	for _, kind := range []string{kindContainer, kindVolume, kindNetwork} {
		assert.Contains(t, string(dropInFor(unitFile{kind: kind}, "/run/user/1/x/parameters.env", "abc", "")), unset, kind)
	}

	dir := t.TempDir()
	p := runPaths{
		unit: filepath.Join(dir, "demo-web-run-1.container"), dropIn: filepath.Join(dir, "demo-web-run-1.container.d"),
		env: filepath.Join(dir, "demo-web-run-1.env"), log: filepath.Join(dir, "demo-web-run-1.log"),
		status: filepath.Join(dir, "demo-web-run-1.status"),
	}
	u := unitFile{name: "demo-web.container", kind: kindContainer, text: []byte(web)}
	require.NoError(t, p.write(u, "demo-web-run-1", nil, ports.RunOptions{}))
	got, err := os.ReadFile(filepath.Join(p.dropIn, dropIn))
	require.NoError(t, err)
	assert.Contains(t, string(got), unset)
}

// A one-shot runs a copy of its service's unit with a drop-in of its own, so
// that drop-in names the service's env file too, or a migrate or a task runs
// without its env secrets (#464).
func TestAOneShotTakesItsServicesEnvFile(t *testing.T) {
	dir := t.TempDir()
	p := runPaths{
		unit: filepath.Join(dir, "demo-web-run-1.container"), dropIn: filepath.Join(dir, "demo-web-run-1.container.d"),
		env: filepath.Join(dir, "demo-web-run-1.env"), log: filepath.Join(dir, "demo-web-run-1.log"),
		status: filepath.Join(dir, "demo-web-run-1.status"), envFile: "/run/demo/env/web.env",
	}
	u := unitFile{name: "demo-web.container", kind: kindContainer, text: []byte(web)}
	require.NoError(t, p.write(u, "demo-web-run-1", nil, ports.RunOptions{}))
	got, err := os.ReadFile(filepath.Join(p.dropIn, dropIn))
	require.NoError(t, err)
	container, _, _ := strings.Cut(string(got), "[Service]")
	assert.Contains(t, container, "\nEnvironmentFile=/run/demo/env/web.env\n")
}

// A changed value a unit names re-creates its container; one it does not name
// does not.
func TestTheDefinitionFollowsTheValuesAUnitNames(t *testing.T) {
	u := unitFile{text: []byte("[Container]\nPublishPort=${DEMO_PARAM_PORT}:80\nExec=sh -c \"echo $$HOME\"\n")}
	before := definition(u, map[string]string{"DEMO_PARAM_PORT": "8080", "OTHER": "1"}, "", nil)
	assert.NotEqual(t, before, definition(u, map[string]string{"DEMO_PARAM_PORT": "8081", "OTHER": "1"}, "", nil))
	assert.Equal(t, before, definition(u, map[string]string{"DEMO_PARAM_PORT": "8080", "OTHER": "2"}, "", nil))
	assert.Equal(t, []string{"DEMO_PARAM_PORT"}, variables(u.text), "`$$` is a literal dollar, not a variable")
}

// A release that adds or removes an env secret for a service changes what its
// container runs with, so the env file is part of the definition; one that
// takes none hashes as before, so an upgrade re-creates nothing (#464).
func TestTheDefinitionFollowsTheEnvFile(t *testing.T) {
	u := unitFile{text: []byte("[Container]\nImage=x\n")}
	before := definition(u, nil, "", nil)
	sum := sha256.Sum256(u.text)
	assert.Equal(t, hex.EncodeToString(sum[:]), before, "a unit with no env file hashes as before")
	assert.NotEqual(t, before, definition(u, nil, "/run/demo/env/app.env", []string{"PW"}))

	// A renamed variable changes what the container runs with; the names
	// are hashed and never the values, since the hash is a label.
	assert.NotEqual(t,
		definition(u, nil, "/run/demo/env/app.env", []string{"PW"}),
		definition(u, nil, "/run/demo/env/app.env", []string{"PASSWORD"}))
}

func TestAWordReachesTheContainerAsOneArgument(t *testing.T) {
	assert.Equal(t, `"a \"b\" $$HOME 100%% \\n"`, systemdWord(`a "b" $HOME 100% \n`))
}

func TestAUnitWithNoContainerReportsWhatItsStateMeans(t *testing.T) {
	state, code := stateOfUnit(unitState{active: "failed", exitStatus: 137})
	assert.Equal(t, ports.StateExited, state)
	assert.Equal(t, 137, code)
	state, _ = stateOfUnit(unitState{active: "inactive"})
	assert.False(t, ports.ServiceState{State: state}.OccupiesVolume(), "a stopped service holds no volume")
	state, _ = stateOfUnit(unitState{active: "deactivating"})
	assert.True(t, ports.ServiceState{State: state}.OccupiesVolume(), "one stopping may still hold it")
}

func TestOnlyAContainersOwnLinesAreFramed(t *testing.T) {
	var out strings.Builder
	w := &lineWriter{out: &out, frame: func(line string) (string, bool) {
		return line, strings.HasPrefix(line, "keep")
	}}
	_, _ = w.Write([]byte("keep 1\ndrop\nkee"))
	_, _ = w.Write([]byte("p 2\n"))
	w.flush()
	assert.Equal(t, "keep 1\nkeep 2\n", out.String())

	e := journalEntry{Message: []byte(`[104,105]`)}
	assert.Equal(t, "hi", e.text(), "a message that is not UTF-8 arrives as bytes")
}

func TestStorageIsReadFromTheFiles(t *testing.T) {
	b, err := checkBundle(bundleOf(t, "demo", map[string]string{
		"demo-web.container": web + "Volume=demo-data.volume:/data\nVolume=${DEMO_DATA_DIR}/up:/up\n",
		"demo-db.container":  web + "Volume=demo-data.volume:/db\n",
		"demo-data.volume":   "[Volume]\n",
	}))
	require.NoError(t, err)
	s := b.storage(map[string]string{"DEMO_DATA_DIR": "/srv/demo"})
	require.Len(t, s.Volumes, 1)
	assert.Equal(t, ports.NamedVolume{Name: "data", Actual: "systemd-demo-data", Services: []string{"db", "web"}}, s.Volumes[0])
	require.Len(t, s.Binds, 1)
	assert.Equal(t, "/srv/demo/up", s.Binds[0].Source)
}

// A one-shot's log names each line's stream and keeps the order lines arrived
// in. A P entry is a piece of a line the next entry of that stream continues,
// and the last one of a stream, with no newline after it, is how it ended.
func TestAOneShotsLogIsReadBackStreamByStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.log")
	require.NoError(t, os.WriteFile(path, []byte(
		"2026-11-26T17:44:33.1+03:00 stdout F out\n"+
			"2026-11-26T17:44:33.2+03:00 stderr P er\n"+
			"2026-11-26T17:44:33.3+03:00 stdout F \n"+
			"2026-11-26T17:44:33.4+03:00 stderr F r\n"+
			"2026-11-26T17:44:33.5+03:00 stdout P last\n"), 0o600))
	stdout, stderr, output, truncated := readRunLog(path)
	assert.Equal(t, "out\n\nlast", stdout, "a blank line stays, and the unterminated end is kept")
	assert.Equal(t, "err", stderr, "the pieces of one line are joined")
	assert.Equal(t, "out\nerr\nlast", output, "the tail keeps arrival order and drops blank lines")
	assert.False(t, truncated)

	stdout, _, _, _ = readRunLog(filepath.Join(t.TempDir(), "absent.log"))
	assert.Empty(t, stdout, "a one-shot that wrote nothing has nothing to read")
}

// Each line of an entry of several lines is framed, as compose's and
// launchd's are, so none reads as another container's or loses its source.
func TestEveryLineOfAJournalEntryNamesItsContainer(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the adapter refuses root")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "containers", "systemd", "morzer", "demo")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-web.container"), []byte(web), 0o600))
	entry := `{"MESSAGE":"one\ntwo\n","CONTAINER_NAME":"systemd-demo-web","__REALTIME_TIMESTAMP":"1764171873100000"}` + "\n"
	r := &Runtime{runtimeDir: base, journalctl: "journalctl", runner: journalRun(entry)}
	read := func(timestamps bool) string {
		rc, err := r.Logs(context.Background(), ports.RuntimeConfig{Product: "demo"}, ports.LogOptions{Timestamps: timestamps})
		require.NoError(t, err)
		got, err := io.ReadAll(rc)
		require.NoError(t, err)
		return string(got)
	}
	assert.Equal(t, "systemd-demo-web | one\nsystemd-demo-web | two\n", read(false))
	assert.Equal(t, "systemd-demo-web | 2025-11-26T15:44:33.1Z one\nsystemd-demo-web | 2025-11-26T15:44:33.1Z two\n", read(true))
}

// journalRun is a runner whose journalctl prints the entries it holds.
type journalRun string

func (j journalRun) Run(_ context.Context, c exec.Command) (exec.Result, error) {
	_, err := io.WriteString(c.Stdout, string(j))
	return exec.Result{}, err
}

func (journalRun) Look(name string) (string, error) { return name, nil }

// `release verify` reads the files where no Podman is installed. The product
// is given, so a product whose name holds a dash still has its services told
// apart from its prefix.
func TestTheBundleIsReadWithoutPodman(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "release")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "quadlet"), 0o700))
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "quadlet", name), []byte(text), 0o600))
	}
	write("my-app-web.container", "# ${MY_APP_PARAM_GONE} is not read\n[Container]\n"+
		"Image=${MY_APP_IMAGE_WEB}\nPublishPort=${MY_APP_PARAM_PORT}:80\nExec=sh -c \"echo $$HOME\"\n")
	write("my-app-migrate.container", web+"\n[Service]\nType=oneshot\n")
	write("my-app-data.volume", "[Volume]\n")

	got, err := (&Runtime{}).ReadBundle("my-app", root, []string{
		"quadlet/my-app-web.container", "quadlet/my-app-migrate.container", "quadlet/my-app-data.volume",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"migrate", "web"}, got.Services, "a one-shot is a service, a volume is not")
	assert.Equal(t, []string{"MY_APP_IMAGE_WEB", "MY_APP_PARAM_PORT"}, got.Variables)
	assert.False(t, got.ServicesPartial)
	assert.Equal(t, []string{"data"}, got.Volumes, "the .volume unit is a named volume (RFC 0063)")

	// So is a Volume= whose source is a name, which Podman creates; a path is
	// a bind mount.
	write("my-app-web.container", web+"Volume=cache:/var/cache\nVolume=/srv/conf:/etc/app\n")
	got, err = (&Runtime{}).ReadBundle("my-app", root, []string{"quadlet/my-app-web.container"})
	require.NoError(t, err)
	assert.Equal(t, []string{"cache"}, got.Volumes)

	// A specifier that expands to a path is a bind mount; one that expands
	// to a unit name is a volume Podman creates (RFC 0063, #463).
	write("my-app-web.container", web+"Volume=%N:/data\nVolume=%h/conf:/etc/app\nVolume=%t/run:/run/app\n")
	got, err = (&Runtime{}).ReadBundle("my-app", root, []string{"quadlet/my-app-web.container"})
	require.NoError(t, err)
	assert.Equal(t, []string{"%N"}, got.Volumes)

	_, err = (&Runtime{}).ReadBundle("other", root, []string{"quadlet/my-app-web.container"})
	assert.ErrorContains(t, err, `does not start with "other-"`)
	// A readable file, so only the release's bounds can refuse it.
	require.NoError(t, os.MkdirAll(filepath.Join(base, "outside"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(base, "outside", "my-app-web.container"), []byte(web), 0o600))
	_, err = (&Runtime{}).ReadBundle("my-app", root, []string{"../outside/my-app-web.container"})
	assert.Error(t, err, "a file outside the release is not read")
}

// No record, line or stream of a one-shot's log is held past the capture
// bound, however long a line the one-shot wrote without a newline.
func TestAOneShotsLogIsBoundedHoweverLongALine(t *testing.T) {
	limit := exec.DefaultMaxCapture
	path := filepath.Join(t.TempDir(), "run.log")
	piece := strings.Repeat("x", limit/2)
	var log strings.Builder
	for range 4 {
		log.WriteString("2026-11-26T17:44:33.1+03:00 stdout P " + piece + "\n")
	}
	log.WriteString("2026-11-26T17:44:33.2+03:00 stdout F end\n")
	log.WriteString("2026-11-26T17:44:33.3+03:00 stderr F " + strings.Repeat("y", 2*limit) + "\n")
	require.NoError(t, os.WriteFile(path, []byte(log.String()), 0o600))

	stdout, stderr, output, truncated := readRunLog(path)
	assert.True(t, truncated)
	assert.LessOrEqual(t, len(stdout), limit, "the pieces of one line are bounded as they are joined")
	assert.LessOrEqual(t, len(stderr), limit, "one record is bounded as it is read")
	assert.LessOrEqual(t, len(output), 2*limit)
}

// The copy of a service a one-shot runs has a container of its own, so a
// service that names its container keeps running beside it; and its timeout
// keeps a fraction of a second.
func TestAOneShotsCopyNamesItsOwnContainer(t *testing.T) {
	dir := t.TempDir()
	p := runPaths{
		unit: filepath.Join(dir, "demo-web-run-1.container"), dropIn: filepath.Join(dir, "demo-web-run-1.container.d"),
		env: filepath.Join(dir, "demo-web-run-1.env"), log: filepath.Join(dir, "demo-web-run-1.log"),
		status: filepath.Join(dir, "demo-web-run-1.status"),
	}
	u := unitFile{name: "demo-web.container", kind: kindContainer, text: []byte(web + "ContainerName=demo-web-1\n")}
	require.NoError(t, p.write(u, "demo-web-run-1", nil, ports.RunOptions{Timeout: 1500 * time.Millisecond}))
	got, err := os.ReadFile(filepath.Join(p.dropIn, dropIn))
	require.NoError(t, err)
	assert.Contains(t, string(got), "\nContainerName=demo-web-run-1\n")
	assert.Contains(t, string(got), "\nTimeoutStartSec=1500ms\n")
}

// With no service installed, as after a reboot before the first apply, an
// unfiltered journal would be every other service's, so nothing is read.
func TestLogsWithNothingInstalledReadNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the adapter refuses root")
	}
	r := &Runtime{runtimeDir: t.TempDir()}
	rc, err := r.Logs(context.Background(), ports.RuntimeConfig{Product: "demo"}, ports.LogOptions{})
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// recorder is a runner that runs nothing and remembers what it was asked.
type recorder struct{ argv, env [][]string }

func (r *recorder) Run(_ context.Context, cmd exec.Command) (exec.Result, error) {
	r.argv = append(r.argv, cmd.Argv)
	r.env = append(r.env, cmd.Env)
	return exec.Result{}, nil
}
func (r *recorder) Look(name string) (string, error) { return name, nil }

// systemd runs the units on this user's Podman, so a CONTAINER_HOST or a
// CONTAINER_CONNECTION in the manager's environment reaches none of the
// commands that drive them (RFC 0023 row 61). The rest of the environment
// still does.
func TestNoCommandIsSentToAPodmanElsewhere(t *testing.T) {
	t.Setenv("CONTAINER_HOST", "tcp://127.0.0.1:1")
	t.Setenv("CONTAINER_CONNECTION", "elsewhere")
	rec := &recorder{}
	r := &Runtime{runner: rec, podman: "podman", systemctl: "systemctl", generator: "generator"}
	ctx := context.Background()

	_, err := r.HasImage(ctx, "busybox")
	require.NoError(t, err)
	_, err = r.systemctlUser(ctx, time.Minute, "daemon-reload")
	require.NoError(t, err)
	require.NoError(t, r.generate(ctx, bundle{product: "demo"}))
	rc, err := r.stream(ctx, []string{"journalctl", "--user"}, func(line string) (string, bool) { return line, true })
	require.NoError(t, err)
	_, err = io.ReadAll(rc)
	require.NoError(t, err)

	require.Len(t, rec.env, 4)
	for i, env := range rec.env {
		var names []string
		for _, kv := range env {
			name, _, _ := strings.Cut(kv, "=")
			names = append(names, name)
		}
		assert.NotContains(t, names, "CONTAINER_HOST", rec.argv[i])
		assert.NotContains(t, names, "CONTAINER_CONNECTION", rec.argv[i])
		assert.Contains(t, names, "PATH", rec.argv[i])
	}
}

// An installed `.volume` file and the declared one of the same name may set
// different names; Down with volumes removes both.
func TestBothNamesOfAVolumeAreRemoved(t *testing.T) {
	rec := &recorder{}
	r := &Runtime{runner: rec, podman: "podman"}
	b := bundle{product: "demo", units: []unitFile{
		{name: "demo-data.volume", kind: kindVolume, entries: []entry{{section: "Volume", key: "VolumeName", value: "demo-old"}}},
		{name: "demo-data.volume", kind: kindVolume, entries: []entry{{section: "Volume", key: "VolumeName", value: "demo-new"}}},
	}}
	require.NoError(t, r.removeVolumes(context.Background(), b))
	var removed []string
	for _, a := range rec.argv {
		removed = append(removed, a[len(a)-1])
	}
	assert.ElementsMatch(t, []string{"demo-old", "demo-new"}, removed)
}

// scripted is a runner that runs nothing, keeps the drop-in of the copy a
// one-shot starts, and reports that copy ended in success.
type scripted struct {
	dir    string
	dropIn string
}

func (s *scripted) Run(_ context.Context, cmd exec.Command) (exec.Result, error) {
	if slices.Contains(cmd.Argv, "start") {
		matches, _ := filepath.Glob(filepath.Join(s.dir, "containers", "systemd", "morzer", "*", "*-run-*.container.d", dropIn))
		if len(matches) == 1 {
			data, _ := os.ReadFile(matches[0])
			s.dropIn = string(data)
		}
	}
	if slices.Contains(cmd.Argv, "show") {
		return exec.Result{Stdout: "ActiveState=inactive\nSubState=dead\nResult=success\nExecMainStatus=0\n"}, nil
	}
	return exec.Result{}, nil
}
func (s *scripted) Look(name string) (string, error) { return name, nil }

// Through RunOneShot, not the drop-in writer alone: the copy a migrate or a
// task runs names the service's env file (#464).
func TestRunOneShotHandsItsCopyTheEnvFile(t *testing.T) {
	runtimeDir := t.TempDir()
	runner := &scripted{dir: runtimeDir}
	r := &Runtime{
		runner: runner, podman: "podman", systemctl: "systemctl", generator: "generator",
		runtimeDir: runtimeDir, runID: func() string { return "1" },
	}
	cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web})
	cfg.EnvFiles = map[string]string{"web": "/run/demo/env/web.env"}
	cfg.EnvFileVariables = map[string][]string{"web": {"PW"}}

	_, err := r.RunOneShot(context.Background(), cfg, "web", ports.RunOptions{Argv: []string{"true"}})
	require.NoError(t, err)
	container, _, _ := strings.Cut(runner.dropIn, "[Service]")
	assert.Contains(t, container, "\nEnvironmentFile=/run/demo/env/web.env\n", "the copy ran without the env file")
}

// cancelledRun is a runner whose one-shot prints, and is then cancelled while
// `systemctl start` waits on it, as a task's deadline cancels it.
type cancelledRun struct {
	dir    string
	cancel context.CancelFunc
}

func (c *cancelledRun) Run(ctx context.Context, cmd exec.Command) (exec.Result, error) {
	if !slices.Contains(cmd.Argv, "start") {
		return exec.Result{}, nil
	}
	units, _ := filepath.Glob(filepath.Join(c.dir, "containers", "systemd", "morzer", "*", "*-run-*.container"))
	if len(units) == 1 {
		log := strings.TrimSuffix(units[0], ".container") + ".log"
		_ = os.WriteFile(log, []byte("2026-12-13T10:00:00.000000000Z stdout F indexed 12 of 40\n"+
			"2026-12-13T10:00:01.000000000Z stderr F waiting for the index lock\n"), 0o600)
	}
	c.cancel()
	return exec.Result{}, ctx.Err()
}
func (c *cancelledRun) Look(name string) (string, error) { return name, nil }

// A one-shot cancelled part way, by its deadline say, keeps what it printed
// until then: the caller shows it as a failure's (RFC 0035 decision 21).
func TestACancelledOneShotKeepsWhatItPrinted(t *testing.T) {
	runtimeDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{
		runner: &cancelledRun{dir: runtimeDir, cancel: cancel}, podman: "podman", systemctl: "systemctl",
		generator: "generator", runtimeDir: runtimeDir, runID: func() string { return "1" },
	}
	cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web})

	res, err := r.RunOneShot(ctx, cfg, "web", ports.RunOptions{Argv: []string{"true"}})
	require.ErrorIs(t, err, domain.ErrInterrupted)
	assert.Contains(t, res.Stdout, "indexed 12 of 40")
	assert.Contains(t, res.Stderr, "waiting for the index lock")
}

// Environment= is split as Quadlet splits it, pinned by its generator's
// --dryrun on Podman 6.1.1: a backslash escapes the next character in and out
// of quotes, quotes join mid-word, and a line with an escape Quadlet does not
// support is dropped whole (#464).
func TestEnvironmentIsSplitAsQuadletSplitsIt(t *testing.T) {
	u := unitFile{entries: []entry{
		{section: "Container", key: "Environment", value: `"OTHER=a\"b" PW=old`},
		{section: "Container", key: "Environment", value: `'Q=a\'b' R=2`},
		{section: "Container", key: "Environment", value: `"S=x y"z T=1`},
		{section: "Container", key: "Environment", value: `A=1\ DROPPED=x`},
		{section: "Container", key: "Environment", value: `\x48EX=1 O\120=2`},
	}}
	assert.Equal(t, []string{"HEX", "OP", "OTHER", "PW", "Q", "R", "S", "T"}, u.environmentNames())
}

// A bare Environment=PW becomes podman --env PW, which forwards whatever PW
// holds in Podman's own environment over the env file, measured on Podman
// 6.1.1; so it shadows the secret as much as PW=value does (#464).
func TestABareEnvironmentNameShadowsAnEnvSecret(t *testing.T) {
	cfg := bundleOf(t, "demo", map[string]string{"demo-web.container": web + "Environment=PW\n"})
	cfg.EnvFiles = map[string]string{"web": "/run/demo/env/web.env"}
	cfg.EnvFileVariables = map[string][]string{"web": {"PW"}}
	_, err := checkBundle(cfg)
	assert.ErrorContains(t, err, "PW")
}

// A user's manager reads one unit directory per product, so a tree is refused
// while it holds the units another tree of the product wrote, naming that
// tree, and not for its own, nor with none (#873).
func TestProbeTreesRefusesTheUnitsAnotherTreeWrote(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the adapter refuses root")
	}
	r := &Runtime{runtimeDir: t.TempDir()}
	mine := domain.UserPaths(t.TempDir(), r.runtimeDir, "demo")
	theirs := domain.PathsUnder(t.TempDir(), "demo")
	require.NoError(t, r.ProbeTrees(context.Background(), mine), "no units")

	dir := filepath.Join(r.runtimeDir, "containers", "systemd", "morzer", "demo")
	write := func(env map[string]string) {
		data, err := environmentFile(env)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, parametersFile), data, 0o600))
	}
	write(map[string]string{"DEMO_DATA_DIR": mine.DataDir(), "DEMO_VERSION": "1.2.0"})
	require.NoError(t, r.ProbeTrees(context.Background(), mine), "its own units")
	// A parameter may name another tree's data, which makes the units no
	// less this tree's.
	write(map[string]string{"DEMO_DATA_DIR": mine.DataDir(),
		"DEMO_PARAM_DATA_DIR": theirs.DataDir(), "DEMO_PARAM_SEED_DATA_DIR": theirs.DataDir()})
	require.NoError(t, r.ProbeTrees(context.Background(), mine), "a parameter naming another tree's data")

	refused := func() {
		t.Helper()
		err := r.ProbeTrees(context.Background(), mine)
		require.ErrorIs(t, err, domain.ErrPreflight)
		assert.Equal(t, "Quadlet runs the units in "+dir+" for the installation of demo under "+theirs.Root()+
			", and a host runs demo from one tree only", domain.AsError(err).Message)
	}
	write(map[string]string{"DEMO_DATA_DIR": theirs.DataDir(), "DEMO_VERSION": "1.2.0"})
	refused()
	// A release whose name holds -param- is read as any other.
	write(map[string]string{"MY_PARAM_APP_DATA_DIR": theirs.DataDir(), "MY_PARAM_APP_PARAM_SEED_DATA_DIR": mine.DataDir()})
	refused()
}
