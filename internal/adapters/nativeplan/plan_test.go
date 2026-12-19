package nativeplan_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// services is §5.2's example: a proxy run from its payload, behind a kill
// switch the release ships, which it depends on.
const services = `services:
  killswitch:
    program: {release: bin/killswitch}
    user: proxy
  xray:
    program: {image: xray, path: xray}
    args: [run, -c, "${DEMO_PARAM_CONFIG}"]
    environment:
      XRAY_LOCATION_ASSET: "${DEMO_PARAM_ASSETS:-/usr/share/xray}"
    user: proxy
    depends_on: [killswitch]
    health:
      - type: tcp
        address: 127.0.0.1:1080
`

var rules = nativeplan.Rules{RequireUser: true, Floor: domain.NativeRuntimesMinManagerVersion}

func parse(t *testing.T, files ...string) (nativeplan.Plan, error) {
	t.Helper()
	read := make([]nativeplan.File, len(files))
	for i, f := range files {
		read[i] = nativeplan.File{Name: "services" + strings.Repeat("-override", i) + ".yaml", Data: []byte(f)}
	}
	return nativeplan.Parse(read, rules)
}

func mustParse(t *testing.T, files ...string) nativeplan.Plan {
	t.Helper()
	p, err := parse(t, files...)
	require.NoError(t, err)
	return p
}

func TestAServiceFileIsReadStrictly(t *testing.T) {
	_, err := parse(t, strings.Replace(services, "    user: proxy\n  xray:", "    usr: proxy\n  xray:", 1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.yaml is not a valid service file")
	assert.Contains(t, err.Error(), "usr")

	// A second document would be dropped unread, typos and all. A marker
	// that starts or ends the one document drops nothing.
	_, err = parse(t, services+"---\nservcies:\n  svc: {}\n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.yaml is not a valid service file")
	assert.Contains(t, err.Error(), "holds more than one YAML document")
	mustParse(t, "---\n"+services+"---\n")
	_, err = parse(t, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the files define no service")
}

// Each refusal is one a deployment would otherwise meet on the machine, or a
// default it would fall back to without saying.
func TestAServiceIsRefusedWhatItCannotRun(t *testing.T) {
	for _, tc := range []struct{ name, service, want string }{
		{"no program", `{user: u}`, "program names neither an image nor a release file"},
		{"two programs", `{program: {image: x, release: bin/x}, user: u}`, "program names both an image and a release file"},
		{"a path for a release file", `{program: {release: bin/x, path: x}, user: u}`, "program.path goes with program.image"},
		{"a release file outside the release", `{program: {release: ../x}, user: u}`, "program.release must be a path inside"},
		{"a backslash", `{program: {release: 'bin\x'}, user: u}`, "program.release must be a path inside"},
		{"an absolute payload path", `{program: {image: x, path: /bin/x}, user: u}`, "program.path must be a path inside"},
		{"a NUL in a payload path", `{program: {image: x, path: "bin/x\0y"}, user: u}`, "program.path must be a path inside"},
		{"a NUL in a release path", `{program: {release: "bin/x\0y"}, user: u}`, "program.release must be a path inside"},
		{"a NUL in working_dir", `{program: {release: bin/x}, user: u, working_dir: "/x\0y"}`, "working_dir must be an absolute"},
		{"an image that is no image name", `{program: {image: "X!", path: x}, user: u}`, `program.image "X!" is not an image name`},
		{"a $ in a literal field", `{program: {release: bin/x}, user: "${USER}"}`, "user is not interpolated"},
		{"a relative working_dir", `{program: {release: bin/x}, user: u, working_dir: data}`, "working_dir must be an absolute"},
		{"an unclean working_dir", `{program: {release: bin/x}, user: u, working_dir: /var/../tmp}`, "working_dir must be an absolute"},
		{"no user", `{program: {release: bin/x}}`, "user is required"},
		{"a variable that is no name", `{program: {release: bin/x}, user: u, environment: {"A-B": x}}`, `environment names "A-B"`},
		{"a restart policy", `{program: {release: bin/x}, user: u, restart: unless-stopped}`, `restart must be on-failure, always or no, got "unless-stopped"`},
		{"a command check", `{program: {release: bin/x}, user: u, health: [{type: command, command: [x]}]}`, "health[0] is a command check"},
		{"a check of no type", `{program: {release: bin/x}, user: u, health: [{url: "http://x"}]}`, "health[0].type is required"},
		{"an http check without its url", `{program: {release: bin/x}, user: u, health: [{type: http}]}`, "health[0].url is required"},
		{"a tcp check without its address", `{program: {release: bin/x}, user: u, health: [{type: tcp}]}`, "health[0].address is required"},
		{"a tcp check with no port", `{program: {release: bin/x}, user: u, health: [{type: tcp, address: localhost}]}`,
			`health[0].address must be host:port, got "localhost"`},
		{"depending on itself", `{program: {release: bin/x}, user: u, depends_on: [svc]}`, "depends_on names the service itself"},
		{"depending on nothing defined", `{program: {release: bin/x}, user: u, depends_on: [ghost]}`, `depends_on names "ghost", which no file defines`},
		{"a one-shot task restarted", `{program: {release: bin/x}, user: u, oneshot: true, restart: always}`, "a one-shot task is never restarted"},
		{"a one-shot task with a check", `{program: {release: bin/x}, user: u, oneshot: true, health: [{type: tcp, address: x:1}]}`, "a one-shot task runs on its own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, "services:\n  svc: "+tc.service+"\n")
			require.Error(t, err)
			assert.Contains(t, err.Error(), `service "svc": `+tc.want)
		})
	}

	t.Run("a working_dir that is no Windows path, under a runtime for Windows", func(t *testing.T) {
		windows := rules
		windows.Windows, windows.RequireUser = true, false
		for _, dir := range []string{`C:\data`, `D:\`, `c:\Program Files\demo`} {
			_, err := nativeplan.Parse([]nativeplan.File{{Name: "s.yaml",
				Data: []byte("services:\n  svc: {program: {release: bin/x.exe}, working_dir: '" + dir + "'}\n")}}, windows)
			require.NoError(t, err, dir)
		}
		for _, dir := range []string{"/data", "C:/data", `C:data`, `\\host\share`, `C:\data\`, `C:\a\..\b`, `C:\a\\b`, `C:\a?b`, "C:\\data\\bad\tname"} {
			_, err := nativeplan.Parse([]nativeplan.File{{Name: "s.yaml",
				Data: []byte("services:\n  svc: {program: {release: bin/x.exe}, working_dir: '" + dir + "'}\n")}}, windows)
			require.Error(t, err, dir)
			assert.Contains(t, err.Error(), "working_dir must be an absolute Windows path", dir)
		}
	})

	t.Run("a name with a dot", func(t *testing.T) {
		_, err := parse(t, "services:\n  my.svc: {program: {release: bin/x}, user: u}\n")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `service "my.svc": a service's name must match`)
	})
	t.Run("depending on a one-shot task", func(t *testing.T) {
		_, err := parse(t, "services:\n  svc: {program: {release: bin/x}, user: u, depends_on: [migrate]}\n"+
			"  migrate: {program: {release: bin/m}, user: u, oneshot: true}\n")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `depends_on names "migrate", a one-shot task`)
	})
	t.Run("a negative stop timeout", func(t *testing.T) {
		_, err := parse(t, "services:\n  svc: {program: {release: bin/x}, user: u, stop_timeout: -1s}\n")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `duration "-1s" must not be negative`)
	})
	t.Run("no service at all", func(t *testing.T) {
		_, err := parse(t, "services: {}\n")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "the files define no service")
	})
	t.Run("a user, where the adapter needs none", func(t *testing.T) {
		_, err := nativeplan.Parse([]nativeplan.File{{Name: "s.yaml",
			Data: []byte("services:\n  svc: {program: {release: bin/x}}\n")}}, nativeplan.Rules{})
		require.NoError(t, err)
	})
}

func TestADependencyCycleIsNamed(t *testing.T) {
	_, err := parse(t, `services:
  a: {program: {release: bin/a}, user: u, depends_on: [b]}
  b: {program: {release: bin/b}, user: u, depends_on: [a]}
  c: {program: {release: bin/c}, user: u}
`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "depends_on forms a cycle: a -> b -> a")
}

func TestServicesStartAfterWhatTheyDependOn(t *testing.T) {
	p := mustParse(t, services+`  migrate:
    program: {image: xray, path: migrate}
    user: proxy
    oneshot: true
`)
	assert.Equal(t, []string{"killswitch", "xray"}, p.Start(), "a one-shot task is not started")
	assert.Equal(t, []string{"xray", "killswitch"}, p.Stop())
	assert.Equal(t, "no", p.Services["migrate"].Restart)
	assert.Equal(t, "on-failure", p.Services["xray"].Restart)
}

// A later file layers as a Compose override does: environment by key,
// depends_on united, every other field it writes replacing.
func TestALaterFileOverlaysAnEarlierOne(t *testing.T) {
	p := mustParse(t, services, `services:
  xray:
    args: [run, -c, /etc/xray.json]
    environment: {XRAY_DEBUG: "1"}
    depends_on: [dns]
  dns:
    program: {release: bin/dns}
    user: proxy
`)
	x := p.Services["xray"]
	assert.Equal(t, []string{"run", "-c", "/etc/xray.json"}, x.Args)
	assert.Equal(t, map[string]string{
		"XRAY_LOCATION_ASSET": "${DEMO_PARAM_ASSETS:-/usr/share/xray}", "XRAY_DEBUG": "1",
	}, x.Environment)
	assert.Equal(t, []string{"killswitch", "dns"}, x.DependsOn)
	assert.Equal(t, nativeplan.Program{Image: "xray", Path: "xray"}, x.Program, "a field it leaves out stays")
	assert.Equal(t, []string{"dns", "killswitch", "xray"}, p.Start())
}

// Every other field a later file writes replaces the earlier one's.
func TestALaterFileReplacesWhatItWrites(t *testing.T) {
	p := mustParse(t, services, `services:
  killswitch:
    program: {image: xray, path: killswitch}
    working_dir: /srv/guard
    user: root
    group: wheel
    restart: always
    stop_timeout: 5s
    health: [{type: http, url: "http://127.0.0.1:9/ready"}]
`)
	k := p.Services["killswitch"]
	assert.Equal(t, nativeplan.Program{Image: "xray", Path: "killswitch"}, k.Program)
	assert.Equal(t, "/srv/guard", k.WorkingDir)
	assert.Equal(t, []string{"root", "wheel", "always"}, []string{k.User, k.Group, k.Restart})
	assert.Equal(t, 5*time.Second, k.StopTimeout)
	assert.Equal(t, "http://127.0.0.1:9/ready", k.Health[0].URL)

	task := mustParse(t, services+"  task: {program: {release: bin/t}, user: u}\n", "services:\n  task: {oneshot: true}\n")
	assert.True(t, task.Services["task"].OneShot)
	assert.Equal(t, []string{"killswitch", "xray"}, task.Start())
}

// locator answers for both programs of the example, each payload or copy at a
// digest the test moves.
type locator struct {
	root    string
	digests map[string]string
}

func newLocator() *locator {
	return &locator{root: "/opt/release-1", digests: map[string]string{"xray": "sha256:aa", "killswitch": "sha256:11"}}
}

func (l *locator) locate(p nativeplan.Program) (nativeplan.Located, error) {
	if p.Image != "" {
		dir := "/var/lib/payloads/" + p.Image + "/" + l.digests[p.Image]
		return nativeplan.Located{Path: dir + "/" + p.Path, Dir: dir, Digest: l.digests[p.Image]}, nil
	}
	name := filepath.Base(p.Release)
	return nativeplan.Located{Path: l.root + "/" + p.Release, Dir: l.root, Digest: l.digests[name]}, nil
}

var env = map[string]string{"DEMO_PARAM_CONFIG": "/etc/xray/config.json"}

func TestValuesAreInterpolatedAsComposeDoes(t *testing.T) {
	for _, tc := range []struct {
		name, value, want, err string
		env                    map[string]string
	}{
		{name: "a doubled dollar", value: "$$HOME", want: "$HOME"},
		{name: "both spellings of a variable", value: "$A/${A}", want: "a/a", env: map[string]string{"A": "a"}},
		{name: ":- with the variable empty", value: "${A:-d}", want: "d", env: map[string]string{"A": ""}},
		{name: "- with the variable empty", value: "${A-d}", want: "", env: map[string]string{"A": ""}},
		{name: "- with the variable unset", value: "${A-d}", want: "d"},
		{name: "unset with no default", value: "${A}", err: "reads A, which is not set, and gives no default"},
		{name: "a form not taken", value: "${A:?no}", err: "a form a service file does not take"},
		{name: "a default reading a variable", value: "${A:-$B}", err: "a default that reads a variable"},
		{name: "an unclosed brace", value: "${A", err: "never closes it"},
		{name: "a lone dollar", value: "100$", err: "names no variable; write $$ for a dollar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParse(t, "services:\n  svc:\n    program: {release: bin/x}\n    user: u\n"+
				"    environment: {V: '"+tc.value+"'}\n")
			defs, err := p.Resolve(ports.RuntimeConfig{Env: tc.env}, newLocator().locate)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), `service "svc": environment V: `)
				assert.Contains(t, err.Error(), tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, defs["svc"].Environment["V"])
		})
	}
}

func TestADefinitionIsWhatTheServiceManagerRuns(t *testing.T) {
	defs, err := mustParse(t, services).Resolve(ports.RuntimeConfig{Env: env}, newLocator().locate)
	require.NoError(t, err)
	x := defs["xray"]
	assert.Equal(t, "/var/lib/payloads/xray/sha256:aa/xray", x.Program)
	assert.Equal(t, "/var/lib/payloads/xray/sha256:aa", x.WorkingDir, "the default is the program's root")
	assert.Equal(t, []string{"run", "-c", "/etc/xray/config.json"}, x.Args)
	assert.Equal(t, "/usr/share/xray", x.Environment["XRAY_LOCATION_ASSET"])
	assert.Equal(t, "proxy", x.User)
}

// Decision 4 restarts a service whose definition changed, so the digest moves
// with what the service runs and with nothing else.
func TestADigestChangesWithWhatTheServiceRunsAlone(t *testing.T) {
	p := mustParse(t, services)
	l := newLocator()
	before, err := p.Resolve(ports.RuntimeConfig{Env: env}, l.locate)
	require.NoError(t, err)
	digests := func(p nativeplan.Plan, l *locator, env map[string]string) (string, string) {
		t.Helper()
		defs, err := p.Resolve(ports.RuntimeConfig{Env: env}, l.locate)
		require.NoError(t, err)
		return defs["xray"].Digest, defs["killswitch"].Digest
	}

	t.Run("a new payload changes its service alone", func(t *testing.T) {
		l := newLocator()
		l.digests["xray"] = "sha256:bb"
		x, k := digests(p, l, env)
		assert.NotEqual(t, before["xray"].Digest, x)
		assert.Equal(t, before["killswitch"].Digest, k)
	})
	t.Run("a release at another root changes nothing", func(t *testing.T) {
		l := newLocator()
		l.root = "/opt/release-2"
		x, k := digests(p, l, env)
		assert.Equal(t, before["xray"].Digest, x)
		assert.Equal(t, before["killswitch"].Digest, k)
	})
	t.Run("a value changes the service that reads it", func(t *testing.T) {
		x, k := digests(p, newLocator(), map[string]string{"DEMO_PARAM_CONFIG": "/etc/other.json"})
		assert.NotEqual(t, before["xray"].Digest, x)
		assert.Equal(t, before["killswitch"].Digest, k)
	})
	t.Run("ordering and checks are not the definition", func(t *testing.T) {
		other := mustParse(t, strings.NewReplacer(
			"    depends_on: [killswitch]\n", "",
			"127.0.0.1:1080", "127.0.0.1:1081",
		).Replace(services))
		x, _ := digests(other, newLocator(), env)
		assert.Equal(t, before["xray"].Digest, x)
	})
	t.Run("the same environment written in another order", func(t *testing.T) {
		other := mustParse(t, services, "services:\n  xray:\n    environment: {B: b, A: a}\n")
		again := mustParse(t, services, "services:\n  xray:\n    environment: {A: a, B: b}\n")
		x1, _ := digests(other, newLocator(), env)
		x2, _ := digests(again, newLocator(), env)
		assert.Equal(t, x1, x2)
	})
}

func TestReadBundleReportsWhatVerifyJudges(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "launchd"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "launchd/services.yaml"), []byte(services), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "bin/killswitch"), []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "launchd/extra.yaml"), []byte(`services:
  dns:
    program: {image: coredns, path: coredns}
    args: ["-conf", "${DEMO_PARAM_COREFILE}"]
    user: proxy
`), 0o644))

	read, err := nativeplan.ReadBundle(root, []string{"launchd/services.yaml", "launchd/extra.yaml"}, rules)
	require.NoError(t, err)
	assert.Equal(t, []string{"dns", "killswitch", "xray"}, read.Services)
	assert.Equal(t, []string{"coredns", "xray"}, read.Payloads)
	assert.Equal(t, []string{"DEMO_PARAM_ASSETS", "DEMO_PARAM_CONFIG", "DEMO_PARAM_COREFILE"}, read.Variables)
	assert.Equal(t, map[string][]string{"xray": {"XRAY_LOCATION_ASSET"}}, read.Environment)
	assert.Equal(t, domain.NativeRuntimesMinManagerVersion, read.MinManagerVersion)

	// The release file a service runs is there, regular and executable.
	for _, tc := range []struct {
		name string
		make func(t *testing.T, path string)
		want string
	}{
		{"missing", func(t *testing.T, p string) { require.NoError(t, os.Remove(p)) }, "bin/killswitch is not in the release"},
		{"a directory", func(t *testing.T, p string) {
			require.NoError(t, os.Remove(p))
			require.NoError(t, os.Mkdir(p, 0o755))
		}, "bin/killswitch is not a regular file"},
		{"not executable", func(t *testing.T, p string) { require.NoError(t, os.Chmod(p, 0o644)) },
			"bin/killswitch is not executable (mode 0644)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, "bin/killswitch")
			require.NoError(t, os.RemoveAll(path))
			require.NoError(t, os.WriteFile(path, nil, 0o755))
			tc.make(t, path)
			_, err := nativeplan.ReadBundle(root, []string{"launchd/services.yaml"}, rules)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `service "killswitch": program.release `+tc.want)
		})
	}

	// Windows keeps no execute bit, so a runtime of its asks for none.
	require.NoError(t, os.Chmod(filepath.Join(root, "bin/killswitch"), 0o644))
	windows := rules
	windows.Windows = true
	_, err = nativeplan.ReadBundle(root, []string{"launchd/services.yaml"}, windows)
	require.NoError(t, err)

	_, err = nativeplan.ReadBundle(root, []string{"launchd/missing.yaml"}, rules)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot read the service file launchd/missing.yaml")

	// An interpolation the files cannot take is refused, the program found.
	require.NoError(t, os.Chmod(filepath.Join(root, "bin/killswitch"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "launchd/bad.yaml"),
		[]byte("services:\n  svc: {program: {release: bin/killswitch}, user: u, args: [\"${A:?x}\"]}\n"), 0o644))
	_, err = nativeplan.ReadBundle(root, []string{"launchd/bad.yaml"}, rules)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `service "svc": "${A:?x}" writes ${A:?x}, a form a service file does not take`)
}

// A profile that gives a service another image leaves the base's image among
// the payloads: an installation without the profile still runs it.
func TestReadBundleKeepsAnImageAProfileReplaces(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "launchd"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "launchd/services.yaml"), []byte(services), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "bin/killswitch"), []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "launchd/alt.yaml"),
		[]byte("services:\n  xray:\n    program: {image: xray-alt, path: xray}\n"), 0o644))

	read, err := nativeplan.ReadBundle(root, []string{"launchd/services.yaml", "launchd/alt.yaml"}, rules)
	require.NoError(t, err)
	assert.Equal(t, []string{"xray", "xray-alt"}, read.Payloads)
}
