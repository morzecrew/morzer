---
title: Variables
icon: lucide/braces
summary: Everything a bundle may reference — Compose interpolation, the configuration-template render context, and where each is available
---

# Variables

A bundle references the manager from three places, and each has its own set of
names. This is the complete list of all three.

| Where you write it | Form | Filled by |
| --- | --- | --- |
| Compose files | `${<PRODUCT>_DATA_DIR}` | [Compose interpolation](#compose-interpolation) |
| Configuration templates | `{{ .Paths.Data }}` | [The render context](#the-render-context) |
| Hooks | `$<PRODUCT>_DATA_DIR` | [The hook ABI](hooks.md) |

`<PRODUCT>` is your release's `metadata.name`, upper-cased, with `-` and `.`
becoming `_`. For the example bundle, whose product is `demo`, `DATA_DIR` is
`DEMO_DATA_DIR`. It is the release's name whatever the installation is called:
a second installation of the same release, named `sandbox`, still reads
`DEMO_DATA_DIR`, while its paths are `/var/lib/sandbox` and so on.

All three are contracts. A rename breaks every bundle in the field, so
`just docs-check` fails the build when a name exists in the code and not on this
page — and when a name is on this page and not in the code.

## Compose interpolation

Your Compose files may interpolate these, and **nothing else**. The runtime
subprocess receives an allow-listed environment plus exactly this set, so a
variable that is not here resolves to its `:-` fallback or to empty.

| Variable | Meaning |
| --- | --- |
| `<PRODUCT>_DATA_DIR` | Persistent product data on the host. |
| `<PRODUCT>_SECRETS_DIR` | The directory secrets are rendered into: a tmpfs on Linux, on disk on a Mac. |
| `<PRODUCT>_CONFIG_FILE` | The rendered configuration file. |
| `<PRODUCT>_RELEASE_DIR` | The unpacked release, for mounting files the bundle ships. |
| `<PRODUCT>_VERSION` | The release version. |
| `<PRODUCT>_PROFILE` | The active deployment profiles, comma-joined in layering order: one name for one, empty for none. |
| `<PRODUCT>_DOMAIN` | The canonical domain. **Absent** when the installation has none, so carry a `:-` fallback. |
| `<PRODUCT>_PLATFORM` | The host's platform: `linux`, `darwin` or `windows`, the words `requirements.platforms` uses. Needs [0.24.0](#where-the-release-runs). |
| `<PRODUCT>_ARCHITECTURE` | The host's architecture: `amd64` or `arm64`, the words `requirements.architectures` uses. Needs [0.24.0](#where-the-release-runs). |

Three families take their names from your release:

| Family | One per | Example |
| --- | --- | --- |
| `<PRODUCT>_IMAGE_<NAME>` | entry in `images` | `app` → `${DEMO_IMAGE_APP}` |
| `<PRODUCT>_PARAM_<NAME>` | entry in [`parameters`](parameters.md) | `http_port` → `${DEMO_PARAM_HTTP_PORT}` |
| `<PRODUCT>_ENV_FILE_<SERVICE>` | service that takes a secret as a [variable](manifest.md#env) | `app` → `env_file: ${DEMO_ENV_FILE_APP}` |

`-` and `.` in an image or service name become `_`: `web-ui` is
`DEMO_IMAGE_WEB_UI`.
Parameter names are already restricted to lowercase, digits and underscores, so
they only upper-case.

A [text parameter](parameters.md#text-values) arrives whole, newlines
included. The manager gives Compose its variables in the process environment,
never through an env file, and Compose interpolates a multi-line value intact.

```yaml
services:
  app:
    image: ${DEMO_IMAGE_APP:-registry.example/demo/app@sha256:…}
    ports:
      - "${DEMO_PARAM_HTTP_PORT:-18080}:8080"
    volumes:
      - ${DEMO_CONFIG_FILE:-/etc/demo/application.yaml}:/etc/demo/application.yaml:ro
      - ${DEMO_DATA_DIR:-/var/lib/demo/data}:/var/lib/demo:rw
```

!!! tip "Mount a rendered file so Docker cannot invent it"

    With the short syntax above, a container that starts while its bind
    source is missing gets an empty **directory** created at that path, and the
    next render finds a directory where its file belongs. The long syntax with
    `create_host_path: false` makes Docker refuse to start the container
    instead:

    ```yaml
    volumes:
      - type: bind
        source: ${DEMO_CONFIG_FILE:-/etc/demo/application.yaml}
        target: /etc/demo/application.yaml
        read_only: true
        bind: {create_host_path: false}
    ```

    A first `apply` that fails takes down the containers it started, so
    they do not restart over the files its rollback removes. A render that
    finds a directory at a target says so, and names the `rmdir`.

!!! warning "Nothing from your shell reaches a Compose file"

    Setting `DEMO_ANYTHING` in the environment you run `morzer` from does not
    interpolate. The manager builds the runtime's environment from a fixed
    allow-list — `PATH`, `HOME`, `TMPDIR`, the `XDG_*` directories, Docker's own
    client configuration, `SSH_AUTH_SOCK` and the proxy variables — plus the
    table above.

    This is deliberate. The environment used to be inherited wholesale, which
    meant any product-prefixed variable in a shell silently interpolated:
    undocumented, unvalidated, unrecorded, and invisible to the manifest. A
    value an operator should be able to change is a
    [parameter](parameters.md).

**Secrets are absent from this list on purpose.** They reach containers as files
under `<PRODUCT>_SECRETS_DIR`, referenced by a Compose `secrets:` block, and
not as environment — an environment variable is visible to anyone who can run
`docker inspect`. The one exception is a secret that declares
[`env`](manifest.md#env), for an image that reads it nowhere else: it reaches
that image's environment through an env file, and its value is still never one
of these variables.

## The render context

Configuration templates are Go templates. These are the top-level names
available:

| Field | Holds |
| --- | --- |
| `.Installation` | `.ID`, `.Product`, `.Profile`, `.Profiles`, `.Domains`, `.Domain` (the first), `.URL`, `.Runtime`. Its profile fields are the recorded selection, which a one-run `--profile` does not change. `.Runtime` is the runtime it runs under, which `init` fixes. |
| `.Release` | `.Name`, `.Version`, `.Digest`, `.Root`, `.Vendor`. |
| `.Profile` | The active profile, as a string, empty for none. With several selected it fails the render: use `.Profiles`. |
| `.Profiles` | The active profiles, a list in layering order, empty for none. |
| `.Paths` | `.Etc`, `.Var`, `.Run`, `.Opt`, `.Data`, `.Backups`, `.Secrets`, `.Generated`. |
| `.Secrets` | Secret name → the **path** of its rendered file. Never a value. |
| `.Domains` | Every configured domain, first one canonical. |
| `.Parameters` | Every declared [parameter](parameters.md), holding the operator's value or the release's default. |
| `.Host` | `.Platform`, `linux`, `darwin` or `windows`, and `.Architecture`, `amd64` or `arm64`: the machine the template renders on, and nothing that tells one machine from another. |

```yaml
server:
  url: {{ .Installation.URL | default "http://localhost:8080" }}
  http_port: {{ .Parameters.http_port }}
  domains:
{{- range .Domains }}
    - {{ . }}
{{- end }}

release:
  name: {{ .Release.Name }}
  version: {{ .Release.Version }}

paths:
  data: {{ .Paths.Data }}

secrets:
  db_password_file: {{ secretFile .Secrets "db_password" }}
```

`secretFile` is a helper that fails loudly when the named secret is not
declared, rather than rendering an empty path a service would then fail to open
with no explanation.

`has` tests whether a list holds a name, which is how a template asks about one
profile of a selection:

```yaml
{{- if has "xdns" .Profiles }}
dns_tunnel: enabled
{{- end }}
```

`.Profile` stops the render when several profiles are selected, because `eq
.Profile "xdns"` would otherwise be false under a selection that holds `xdns`.
Only a release that declares [`combinable`](manifest.md#combinable-profiles) can
have several selected, so its templates use `.Profiles`. `.Profiles` and `has`
need `compatibility.min_manager_version` of at least `0.15.0`.

### lines

`lines` splits a [text parameter](parameters.md#text-values) into its lines
for a `range`. An empty value is no lines:

```yaml
rules:
{{- range lines .Parameters.rules }}
  - {{ printf "%q" . }}
{{- else }} []
{{- end }}
```

The `else` branch renders `rules: []` for an empty value. Without it the key
would have no value, which YAML reads as null rather than as an empty list.
`printf "%q"` writes each line as a double-quoted string, so `a: b` stays a
string and `hello # note` keeps its comment. `quote` escapes `"` but not `\`,
so it is not safe for this.

A fragment pasted whole keeps its indentation with `indent`:

```yaml
extra:
{{ .Parameters.fragment | indent 2 }}
```

A product that reads a file rather than its own configuration gets one from a
template whose body is the value, `{{ .Parameters.rules }}`, rendered to a
target the Compose file mounts. `lines` needs
`compatibility.min_manager_version` of at least `0.15.0`, as `text` does.

### split

`split` is `join`'s counterpart: it turns a list held in one parameter into a
list a template can `range` over. Each item is trimmed and an empty one is
dropped, so `"a.example, b.example,"` gives two items:

```yaml
outbounds:
{{- range $i, $server := split "," .Parameters.servers }}
  - tag: upstream-{{ $i }}
    address: {{ $server }}
{{- end }}
```

The separator comes first, so it also reads as a pipeline:
`.Parameters.servers | split ","`. An empty separator stops the render. An
empty value gives no items, so a `range` renders nothing, and its `else`
branch runs. `split` needs `compatibility.min_manager_version` of at least
`0.15.0`.

### Values that differ by installation

Four functions give each installation its own value for something you would
otherwise fix, such as an interval, a cron minute, an order or a pick from a
list, so a fleet does not run in step:

```yaml
checks:
  interval: {{ intRange "check-interval" 50 70 }}s
backup:
  schedule: "{{ intRange "backup-minute" 0 59 }} 3 * * *"
upstream: {{ pick "upstream" (split "," .Parameters.upstreams) }}
```

| Function | Returns |
| --- | --- |
| `hash <string>` | The SHA-256 of the string, in lower-case hex. |
| `pick <key> <list>` | One element of the list. |
| `shuffle <key> <list>` | The list in another order, each element once. |
| `intRange <key> <min> <max>` | An integer from `min` to `max`, both included. |

`pick`, `shuffle` and `intRange` are seeded by the installation's id and the key
you name. The same key gives the same value in every template of one
installation, on every render, and after an `installation import`, which keeps
the id. Across installations the values spread out evenly, and two share one
only by chance. A new `init` is a new id, so a value that must survive a
reinstall belongs in a parameter. Keep a key once you ship it: renaming it
moves every installation to a new value.

The values are not secret. The installation's id is in fleet rows, backups and
`status --json`, and anyone who knows it can compute every value. Anything that
must stay private goes in a [secret](secret-commands.md).

`min` and `max` take numbers or strings holding integers, so a parameter works
as a bound: `{{ intRange "poll" 30 .Parameters.max_poll }}`. A list is what
`split`, `lines`, `.Profiles` and `.Domains` give. An empty key, an empty list,
a bound that is not an integer, and `min` above `max` each stop the render,
naming the function and its key. `release verify --render-check` renders with a
fixed id, so its output is the same on every run.

A release whose configuration templates call any of the four needs
`compatibility.min_manager_version` of at least `0.20.0`. `release verify`, and
loading the bundle, refuse one that declares less, naming the template and the
function. An older manager does not have them, and would otherwise fail
partway through `apply`.

### Where the release runs

A template can branch on the machine and the runtime, so one release can carry
what differs between them:

```gotemplate
{{- if eq .Host.Platform "linux" }}
  "inbounds": [{"protocol": "tun", "settings": {"name": "xray0"}}],
{{- else }}
  "inbounds": [{"protocol": "socks", "listen": "127.0.0.1", "port": 1080}],
{{- end }}
```

| Name | Values |
| --- | --- |
| `.Host.Platform` | `linux`, `darwin` or `windows` |
| `.Host.Architecture` | `amd64` or `arm64` |
| `.Installation.Runtime` | `compose` or `quadlet`; `compose` for an installation from before runtimes were recorded |

A Compose file or a Quadlet unit reads the first two as
`<PRODUCT>_PLATFORM` and `<PRODUCT>_ARCHITECTURE`. It does not get the runtime,
because only one runtime reads a given file. A [hook](hooks.md) gets all three.
A container gets none: on a Mac it is a Linux process in Docker Desktop's
virtual machine, so the host's platform would be the wrong answer inside it.

A release that reads any of them needs `compatibility.min_manager_version` of at
least `0.24.0`, since an older manager does not set them:

- A configuration template is checked when the bundle loads, so
  `release verify`, `apply` and every manager from 0.24.0 refuse one that
  declares less. The check finds `Host` and `Runtime` wherever the template
  reads them, including after `with` or inside a `define`.
- A runtime file is checked by `release verify`, `build`, `pack`, `push` and
  `archive`. A file they cannot follow, such as an interpolated `include` or
  `env_file`, is not checked, and they warn while the floor is not declared.

A bundle that skips those commands reaches an older manager with the variable
unset. In a Compose file, give it a fallback, `${DEMO_PLATFORM:-linux}`.
systemd has no fallback form, so a Quadlet unit that reads either needs the
floor.

!!! danger "`.Secrets` holds paths, never values"

    A configuration file in `/etc` must never contain a credential. The render
    context carries the *path* of each rendered secret so the product opens the
    file itself, and the acceptance run asserts that no secret value appears in
    the rendered configuration.

There is deliberately **no** access to the process environment. A template that
could read `os.Environ()` would be a second unvalidated channel of exactly the
kind the Compose allow-list closes — anything an operator should be able to
change is a [parameter](parameters.md).

## The hook ABI

Hooks receive the same product-namespaced variables plus the ones that only make
sense during an operation — the operation id, the phase, the previous version,
`DRY_RUN`. See [Hooks](hooks.md) for the full table and the result descriptor.

Parameters reach hooks too, under the same `<PRODUCT>_PARAM_<NAME>` names the
Compose files use, so a hook and a topology file refer to a port the same way.
