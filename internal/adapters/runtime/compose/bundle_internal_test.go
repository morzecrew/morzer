package compose

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
)

// TestReadBundleReportsWhatTheFilesDefineAndInterpolate reads the files the
// way `release verify` does, with no Docker: services from every file, and the
// variables in values only.
func TestReadBundleReportsWhatTheFilesDefineAndInterpolate(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	write("compose/compose.yaml", `services:
  app:
    # image: ${DEMO_IMAGE_OLD}
    image: ${DEMO_IMAGE_APP:-registry.example/app@sha256:1}
    command: ["sh", "-c", "echo $$HOME $DEMO_PARAM_PORT"]
    environment:
      URL: http://${DEMO_DOMAIN:-${DEMO_FALLBACK}}/
`)
	write("compose/db.yaml", "services:\n  db:\n    image: ${DEMO_IMAGE_DB}\n")

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose/compose.yaml", "compose/db.yaml"})
	require.NoError(t, err)

	assert.Equal(t, []string{"app", "db"}, got.Services)
	assert.False(t, got.ServicesPartial)
	// Not DEMO_IMAGE_OLD, which is a comment, nor HOME, which `$$`
	// escapes; DEMO_FALLBACK, which a default nests.
	assert.Equal(t, []string{
		"DEMO_DOMAIN", "DEMO_FALLBACK", "DEMO_IMAGE_APP", "DEMO_IMAGE_DB", "DEMO_PARAM_PORT",
	}, got.Variables)
}

// TestReadBundleFollowsAnIncludeInsideTheBundle reads an included file as
// Compose does, relative to the file including it, in both spellings.
func TestReadBundleFollowsAnIncludeInsideTheBundle(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "compose", "db"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose", "compose.yaml"),
		[]byte("include:\n  - other.yaml\n  - path: [db/db.yaml]\nservices:\n  app:\n    image: x\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose", "other.yaml"),
		[]byte("services:\n  worker:\n    image: ${DEMO_IMAGE_WORKER}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose", "db", "db.yaml"),
		[]byte("include: [../other.yaml]\nservices:\n  db:\n    image: ${DEMO_IMAGE_DB}\n"), 0o600))

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose/compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{"app", "db", "worker"}, got.Services)
	assert.False(t, got.ServicesPartial)
	assert.Equal(t, []string{"DEMO_IMAGE_DB", "DEMO_IMAGE_WORKER"}, got.Variables)
}

// An include the reader cannot follow inside the bundle, such as a remote one,
// leaves the services it would add unknown.
func TestReadBundleSaysWhenAnIncludeIsOutOfReach(t *testing.T) {
	root := t.TempDir()
	for _, inc := range []string{
		"oci://registry.example/stack:1",
		"/etc/stack.yaml",
		"../../stack.yaml",
		"${STACK_DIR}/stack.yaml",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"),
			[]byte("include:\n  - "+inc+"\nservices:\n  app:\n    image: x\n"), 0o600))

		got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
		require.NoError(t, err, inc)
		assert.Equal(t, []string{"app"}, got.Services, inc)
		assert.True(t, got.ServicesPartial, inc)
	}
}

// TestReadBundleReportsEachServicesEnvironment: Compose gives `environment:`
// precedence over `env_file:`, so verify needs the names in both spellings
// (RFC 0064 decision 14).
func TestReadBundleReportsEachServicesEnvironment(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"), []byte(`services:
  app:
    image: x
    environment:
      PASSWORD: ""
      LOG: info
  db:
    image: y
    environment: ["USER=me", "PASSWORD"]
    env_file: ${DEMO_ENV_FILE_DB}
  web:
    image: z
    env_file:
      - ./static.env
      - path: ${DEMO_ENV_FILE_WEB}
        format: raw
        required: false
    labels:
      note: ${DEMO_ENV_FILE_APP}
`), 0o600))
	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"app": {"LOG", "PASSWORD"}, "db": {"PASSWORD", "USER"}}, got.Environment)
	assert.Equal(t, map[string][]ports.EnvFileEntry{
		"db":  {{Path: "${DEMO_ENV_FILE_DB}", Variables: []string{"DEMO_ENV_FILE_DB"}}},
		"web": {{Path: "./static.env"}, {Path: "${DEMO_ENV_FILE_WEB}", Variables: []string{"DEMO_ENV_FILE_WEB"}, Raw: true, Optional: true}},
	}, got.EnvFiles, "a variable outside env_file names no env file")
}

// TestTheEnvFileLineReachesComposeAsWritten. Unquoted, Compose interpolates
// `$` in an env file's value; escaped and double-quoted, every byte arrives
// (.telltale/specs/0064-a-secret-delivered-as-an-environment-variable/phases/p1.yaml, step 0).
func TestTheEnvFileLineReachesComposeAsWritten(t *testing.T) {
	assert.Equal(t, `PW="a\$HOME'b\"c\\d"`, (&Runtime{}).EnvFileLine("PW", `a$HOME'b"c\d`))
}

// TestReadBundleResolvesExtends: Compose merges what a service extends into
// it, so an inherited `environment:` wins over its env file as its own would.
// Followed in the same file and into a file inside the bundle; one that
// leaves the bundle is not (#464).
func TestReadBundleResolvesExtends(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	write("compose/compose.yaml", `services:
  base:
    image: x
    environment: {PASSWORD: inherited}
  app:
    extends: {service: base}
    env_file: ${DEMO_ENV_FILE_APP}
  worker:
    extends: base
  web:
    extends: {service: common, file: common.yaml}
  far:
    extends: {service: common, file: ../../outside.yaml}
`)
	write("compose/common.yaml", "services:\n  common:\n    image: y\n    environment: [TOKEN=1]\n"+
		"    env_file: ${DEMO_ENV_FILE_WEB}\n")

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose/compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{"PASSWORD"}, got.Environment["app"])
	assert.Equal(t, []string{"PASSWORD"}, got.Environment["worker"], "the short spelling")
	assert.Equal(t, []string{"TOKEN"}, got.Environment["web"], "a file inside the bundle")
	assert.Equal(t, []ports.EnvFileEntry{{Path: "${DEMO_ENV_FILE_WEB}", Variables: []string{"DEMO_ENV_FILE_WEB"}}}, got.EnvFiles["web"],
		"an inherited env_file is the service's too")
	assert.Empty(t, got.Environment["far"], "a file outside the bundle is not read")
	assert.Equal(t, []string{"far"}, got.ExtendsUnread, "and the service says so")
	assert.NotContains(t, got.Services, "common", "a file only extended defines no service of the project")
}

// TestReadBundleReportsTheNamedVolumesTheFilesDefine: what `backup.data: none`
// is refused beside, read with no Docker, external volumes included
// (RFC 0063 decision 6).
func TestReadBundleReportsTheNamedVolumesTheFilesDefine(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"), []byte(`services:
  app:
    image: app
    volumes: [uploads:/srv, ./conf:/etc/app]
volumes:
  uploads: {}
  shared:
    external: true
`), 0o600))

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{"shared", "uploads"}, got.Volumes)
}

// TestReadBundleReadsAStaticEnvFile: Compose applies env files in order and
// a later one wins, so verify needs what a static one sets. One it cannot
// read, interpolated, outside the bundle or missing, says so (#464).
func TestReadBundleReadsAStaticEnvFile(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "compose"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose", "compose.yaml"), []byte(`services:
  app:
    image: x
    env_file: ["${DEMO_ENV_FILE_APP}", ./defaults.env, "${ELSEWHERE}/x.env", ../../out.env, ./missing.env]
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose", "defaults.env"),
		[]byte("# defaults\nexport PW=1\n\n  LOG = info\nBARE\n"), 0o600))

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose/compose.yaml"})
	require.NoError(t, err)
	entries := got.EnvFiles["app"]
	require.Len(t, entries, 5)
	assert.False(t, entries[0].Read, "an interpolated path is not read")
	assert.True(t, entries[1].Read)
	assert.Equal(t, []string{"BARE", "LOG", "PW"}, entries[1].Names)
	for _, e := range entries[2:] {
		assert.False(t, e.Read, e.Path)
	}
}

// TestInheritedEnvFilesComeFirst: Compose merges an extends target's env_file
// entries before the service's own, so the service's own come last and win
// (#464).
func TestInheritedEnvFilesComeFirst(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"), []byte(`services:
  base:
    image: x
    env_file: ["${DEMO_ENV_FILE_APP}"]
  app:
    extends: base
    env_file: [./defaults.env]
`), 0o600))
	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
	require.NoError(t, err)
	var paths []string
	for _, e := range got.EnvFiles["app"] {
		paths = append(paths, e.Path)
	}
	assert.Equal(t, []string{"${DEMO_ENV_FILE_APP}", "./defaults.env"}, paths)
}

// TestAStaticEnvFileIsReadAsComposeReadsIt: Compose ends a name at `=` or
// `:`, after an optional `export`, and skips comments; these lines and what
// they set are the ones measured on Compose 5.5.1 (#464).
func TestAStaticEnvFileIsReadAsComposeReadsIt(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"),
		[]byte("services:\n  app:\n    image: x\n    env_file: [./colon.env]\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "colon.env"),
		[]byte("A: colon-space\nB:colon\n  export C=exported\n# D=comment\nE = spaced\nPASSWORD: default\n"), 0o600))
	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
	require.NoError(t, err)
	require.Len(t, got.EnvFiles["app"], 1)
	assert.Equal(t, []string{"A", "B", "C", "E", "PASSWORD"}, got.EnvFiles["app"][0].Names)
}

// TestReadBundleCollectsWhatAnExtendedServiceReads: Compose merges the
// extended service into the one extending it, so what it interpolates reaches
// the deployment, and the floor and the image and parameter check judge it.
// The other services of a file only extended reach nothing (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md,
// what the reader collects from an extended service).
func TestReadBundleCollectsWhatAnExtendedServiceReads(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	write("compose/compose.yaml", "services:\n  app:\n    extends: {service: common, file: common.yaml}\n")
	write("compose/common.yaml", "services:\n  common:\n    image: ${DEMO_IMAGE_COMMON}\n"+
		"    labels: {platform: \"${DEMO_PLATFORM:-linux}\"}\n  other:\n    image: ${DEMO_IMAGE_OTHER}\n")

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose/compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{"DEMO_IMAGE_COMMON", "DEMO_PLATFORM"}, got.Variables)
}

// TestReadBundleCollectsWhatAStaticEnvFileReads: Compose interpolates an env
// file's values unless its entry says `format: raw`, so `X=${DEMO_PLATFORM}`
// there reads the variable as a Compose file would (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md,
// variables read inside an env file).
func TestReadBundleCollectsWhatAStaticEnvFileReads(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"), []byte(`services:
  app:
    image: x
    env_file: [./read.env, {path: ./raw.env, format: raw}]
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "read.env"),
		[]byte("# ${DEMO_COMMENTED}\nARCH=${DEMO_ARCHITECTURE}\nPRICE=$$5\nLITERAL='${DEMO_QUOTED}'\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "raw.env"), []byte("P=${DEMO_PLATFORM}\n"), 0o600))

	got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{"DEMO_ARCHITECTURE"}, got.Variables)
}

// TestAStaticEnvFileValueIsReadAsComposeReadsIt: each row is an env file run
// through `docker compose config` on Compose 5.7.1 with DEMO_PLATFORM=darwin,
// and compose is what it printed, `$$` being its literal dollar (#620). A
// value Compose interpolates reads the variable, a literal one does not, and a
// file Compose refuses is one verify cannot read.
func TestAStaticEnvFileValueIsReadAsComposeReadsIt(t *testing.T) {
	platform := []string{"DEMO_PLATFORM"}
	for _, tc := range []struct {
		name, env, compose string
		read               bool
		names, variables   []string
	}{
		{
			name: "a dollar before an escaped backslash leaves the variable live",
			env:  `V="$\\${DEMO_PLATFORM}"` + "\n", compose: `$$\darwin`,
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a double-quoted value goes on to the next line",
			env:  "V=\"first\n${DEMO_PLATFORM} \"\n", compose: "first\ndarwin ",
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a single-quoted value goes on to the next line, and sets no name there",
			env:  "V='first\nkey=${DEMO_PLATFORM}'\n", compose: "first\nkey=$${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "a space and a hash start a comment",
			env:  "V=ok # ${DEMO_PLATFORM}\n", compose: "ok",
			read: true, names: []string{"V"},
		},
		{
			name: "a comment can follow a closing double quote",
			env:  `V="ok" # ${DEMO_PLATFORM}` + "\n", compose: "ok",
			read: true, names: []string{"V"},
		},
		{
			name: "a hash right after a closing double quote starts a comment",
			env:  `V="ok"#${DEMO_PLATFORM}` + "\n", compose: "ok",
			read: true, names: []string{"V"},
		},
		{
			name: "a hash with no space before it is part of the value",
			env:  "V=ok#${DEMO_PLATFORM}\n", compose: "ok#darwin",
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a tab and a hash are part of the value",
			env:  "V=ok\t# ${DEMO_PLATFORM}\n", compose: "ok\t# darwin",
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a hash first in the value is part of it",
			env:  "V= # ${DEMO_PLATFORM}\n", compose: "# darwin",
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a hash inside double quotes is part of the value",
			env:  `V="a # ${DEMO_PLATFORM}"` + "\n", compose: "a # darwin",
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a hash and a dollar inside single quotes are literal",
			env:  `V='a # ${DEMO_PLATFORM}'` + "\n", compose: "a # $${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "an escaped double quote does not close the value",
			env:  `V="a \" ${DEMO_PLATFORM}"` + "\n", compose: `a " darwin`,
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "an escaped single quote does not close a single-quoted value",
			env:  `V='a\'${DEMO_PLATFORM}'` + "\n", compose: "a'$${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "an escaped backslash in double quotes leaves the dollar live",
			env:  `V="\\${DEMO_PLATFORM}"` + "\n", compose: `\darwin`,
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a backslash escapes nothing unquoted",
			env:  `V=\\${DEMO_PLATFORM}` + "\n", compose: `\\darwin`,
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a backslash before a dollar unquoted is a backslash",
			env:  `V=\${DEMO_PLATFORM}` + "\n", compose: `\darwin`,
			read: true, names: []string{"V"}, variables: platform,
		},
		{
			name: "a backslash before a dollar in double quotes makes it literal",
			env:  `V="\${DEMO_PLATFORM}"` + "\n", compose: "$${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "an escaped backslash then an escaped dollar is literal",
			env:  `V="\\\${DEMO_PLATFORM}"` + "\n", compose: `\$${DEMO_PLATFORM}`,
			read: true, names: []string{"V"},
		},
		{
			name: "a backslash before a brace escapes nothing",
			env:  `V="$\{DEMO_PLATFORM}"` + "\n", compose: `$$\{DEMO_PLATFORM}`,
			read: true, names: []string{"V"},
		},
		{
			name: "a doubled dollar unquoted is literal",
			env:  "V=$${DEMO_PLATFORM}\n", compose: "$${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "a doubled dollar in double quotes is literal",
			env:  `V="$${DEMO_PLATFORM}"` + "\n", compose: "$${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "a doubled dollar in single quotes is literal",
			env:  `V='$${DEMO_PLATFORM}'` + "\n", compose: "$$$${DEMO_PLATFORM}",
			read: true, names: []string{"V"},
		},
		{
			name: "a statement after a closing quote is read",
			env:  `V="a" B=${DEMO_PLATFORM}` + "\n", compose: "B: darwin, V: a",
			read: true, names: []string{"B", "V"}, variables: platform,
		},
		{
			name:    "other text after a closing quote is refused",
			env:     `V="a"b${DEMO_PLATFORM}` + "\n",
			compose: `refused: line 1: unexpected character "$" in variable name "b${DEMO_PLATFORM}"`,
		},
		{
			name:    "an unterminated double quote is refused",
			env:     "V=\"a ${DEMO_PLATFORM}\n",
			compose: `refused: line 2: unterminated quoted value "a ${DEMO_PLATFORM}`,
		},
		{
			name:    "an unterminated single quote is refused",
			env:     "V='a ${DEMO_PLATFORM}\n",
			compose: `refused: line 2: unterminated quoted value 'a ${DEMO_PLATFORM}`,
		},
		{
			name:    "a space inside a name is refused",
			env:     "A B=${DEMO_PLATFORM}\n",
			compose: "refused: line 1: key cannot contain a space",
		},
		{
			name: "a bare name at the end of the file is the value of the empty name",
			env:  "A=1\nBARE", compose: `"": BARE, A: 1`,
			read: true, names: []string{"A"},
		},
		{
			name: "a bare name ends at its line",
			env:  "BARE\nV=${DEMO_PLATFORM}\n", compose: "V: darwin",
			read: true, names: []string{"BARE", "V"}, variables: platform,
		},
		{
			name: "an empty value ends at its line",
			env:  "E=\nV=${DEMO_PLATFORM}\n", compose: `E: "", V: darwin`,
			read: true, names: []string{"E", "V"}, variables: platform,
		},
		{
			name: "an empty value can end the file",
			env:  "V=", compose: `V: ""`,
			read: true, names: []string{"V"},
		},
		{
			name: "a name may hold dots, dashes and brackets",
			env:  "a.b-c[0]=${DEMO_PLATFORM}\n", compose: "a.b-c[0]: darwin",
			read: true, names: []string{"a.b-c[0]"}, variables: platform,
		},
		{
			name:    "a backslash ending the file inside quotes is refused",
			env:     `V="a\`,
			compose: `refused: line 1: unterminated quoted value "a\`,
		},
		{
			name: "the empty name's value is interpolated",
			env:  "=${DEMO_PLATFORM}\n", compose: `"": darwin`,
			read: true, variables: platform,
		},
		{
			name: "a CRLF line ending reads as a newline",
			env:  "V=\"a ${DEMO_PLATFORM}\"\r\nNEXT=b\r\n", compose: "NEXT: b, V: a darwin",
			read: true, names: []string{"NEXT", "V"}, variables: platform,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "compose.yaml"),
				[]byte("services:\n  app:\n    image: x\n    env_file: [./read.env]\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, "read.env"), []byte(tc.env), 0o600))

			got, err := (&Runtime{}).ReadBundle("demo", root, []string{"compose.yaml"})
			require.NoError(t, err)
			require.Len(t, got.EnvFiles["app"], 1)
			entry := got.EnvFiles["app"][0]
			assert.Equal(t, tc.read, entry.Read, "Compose printed %s", tc.compose)
			assert.Equal(t, tc.names, entry.Names, "Compose printed %s", tc.compose)
			assert.Equal(t, tc.variables, got.Variables, "Compose printed %s", tc.compose)
		})
	}
}
