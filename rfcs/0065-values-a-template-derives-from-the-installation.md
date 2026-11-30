# RFC 0065 — Values a template derives from the installation

- **Status:** ✅ Complete — P1 built 2026-11-29. Decisions 11–15 record what
  the build added, from [logs/rfc-0065-p1.md](../logs/rfc-0065-p1.md).
  ~~📝 Draft —~~ Proposed 2026-11-29 from #446, and ruled by the author the
  same day: decisions 1–4 as recommended. ~~One PR builds it.~~
- **Scope:** Four template functions for configuration templates: `hash`, and
  `pick`, `shuffle` and `intRange`, which are seeded by the installation's id
  and a key the template names. A value is then stable on one installation
  across renders, restarts and imports, and spread across installations.
  Covers how they are seeded, their arguments, what `release verify` renders
  for them, and a manager floor that is checked rather than only documented.
  Contract changes: four functions in the render context, with a minimum
  manager version. No change to the render context's data, to manifest
  fields that interpolate (`requirements.ports`, `health.checks[].url`), or to
  hooks.
- **Related:** [`internal/adapters/render/gotemplate/render.go`](../internal/adapters/render/gotemplate/render.go)
  (`parse`, `Render`, `funcs`);
  [`internal/adapters/render/gotemplate/references.go`](../internal/adapters/render/gotemplate/references.go)
  (`CheckReferences`);
  [`internal/adapters/render/gotemplate/synthetic.go`](../internal/adapters/render/gotemplate/synthetic.go)
  (`SyntheticData`);
  [`internal/cli/release.go`](../internal/cli/release.go)
  (`checkEveryTemplate`);
  [`internal/release/load.go`](../internal/release/load.go) (the secret
  schema's floor, the pattern for a floor checked at load);
  [`internal/domain/manifest_template.go`](../internal/domain/manifest_template.go)
  (a parse-tree walk in the domain);
  [`pages/docs/reference/variables.md`](../pages/docs/reference/variables.md)
  ("The render context").
- **Discussion:** #446.
- **Origin:** a stock Gatus bundle whose checks run on the same fixed
  intervals on every machine of a fleet (#446).

---

## 1. Summary

A configuration template can give each installation its own value for
something the vendor would otherwise fix:

```gotemplate
interval: {{ intRange "check-interval" 50 70 }}s
schedule: "{{ intRange "backup-minute" 0 59 }} 3 * * *"
upstream: {{ pick "upstream" (split "," .Parameters.upstreams) }}
```

`pick`, `shuffle` and `intRange` are seeded with HMAC-SHA256, keyed by the
installation's id, of the key the template names. The same key gives the same
value in every template of one installation. Across installations the values
spread out evenly, and two installations share one only by chance: for a
range or list of `n`, about one pair in `n`.
An import keeps the id, so it keeps the values. `hash` is a plain SHA-256 in
hex. A release that calls any of them needs manager 0.20.0, and `release
verify` and bundle loading both refuse one that does not declare it.

## 2. Motivation

The functions a template has are `secretFile`, `default`, `required`, `join`,
`split`, `quote`, `upper`, `lower`, `trim`, `contains`, `has`, `replace`,
`lines` and `indent`, plus Go's built-ins (`render.go:251-324`). None hashes,
and none does arithmetic, so `.Installation.ID` cannot become a number or a
choice. Every installation of a release then renders the same schedule:

- a sidecar that polls on a fixed interval polls in step across the fleet, and
  an upstream sees the fleet arrive together;
- a job's cron minute is the same on every machine, so all of them hit a shared
  target at once;
- a vendor who wants defaults to differ between installs has to ask the
  operator to set each one by hand.

In #446 a Gatus bundle's checks ran on identical intervals on every machine,
because Gatus has no jitter and the template could not vary its defaults.

## 3. Current state

- **One parse for every use.** `parse` builds a template with `funcs()` and
  `missingkey=error`. Syntax checking and rendering both use it, so a check
  cannot pass what a render then refuses (`render.go:34-55`). `Render` executes
  against a view of `ports.TemplateData` (`render.go:69-92`), which carries the
  installation, its id included (`ports/render.go:43-44`).
- **What `release verify` does with templates.** It parses every
  configuration template (`release.go:512-527`, `release.go:541`), and walks
  each one's parse tree for names the render context lacks, rendering nothing
  (`references.go:26`, `release.go:561`). `--render-check` renders against
  synthetic data whose installation id is
  `00000000-0000-0000-0000-000000000000` (`synthetic.go:36-42`).
- **Floors for functions.** `has`, `lines` and `split` need manager 0.15.0, and
  the reference says so (`variables.md:163`, `variables.md:194`,
  `variables.md:213-214`). Nothing checks it: a release that calls `split`
  under an older floor installs, and the older manager fails at the render, in
  `apply` or `config diff`.
- **A floor checked at load.** The secret schema's `owner` needs 0.6.0, and the
  loader refuses a schema that uses it under a lower floor
  (`load.go:263-277`). The domain already walks a template's parse tree for an
  identifier, to see whether a manifest field calls `has`
  (`manifest_template.go:165-185`).
- **The id.** An installation's id is set at `init`, kept by
  `installation import`, and public: it is in fleet rows, backup manifests and
  `status --json`.

## 4. Goals / Non-goals

**Goals**

- A template can spread a fleet out: an interval, a cron field, an order, a
  pick from a list, each stable on one installation and spread evenly across
  the fleet.
- The same key agrees across templates and across manager versions, so an
  update never moves a schedule by itself.
- A release that uses the functions cannot reach a manager that lacks them.

**Non-goals**

- Secret values. The seed is public, so a derived value is not secret, and
  anything that must be goes in a secret.
- Values that survive a reinstall. A new `init` is a new id; such a value stays
  a parameter.
- General arithmetic or sprig. The function set stays small
  (`render.go:245-250`).
- The two manifest fields that interpolate. Their context stays `.Parameters`,
  `.Profiles` and `has` (RFC 0059 decision 5).

## 5. Design

### 5.1 The functions

| Function | Returns |
| --- | --- |
| `hash <string>` | The SHA-256 of the string, in lower-case hex. Not seeded. |
| `pick <key> <list>` | One element of the list. |
| `shuffle <key> <list>` | A permutation of the list, as a new list. |
| `intRange <key> <min> <max>` | An integer from `min` to `max`, both included. |

### 5.2 The seed

Each seeded function computes `HMAC-SHA256(key: installation id, message:
key)`, and derives from it:

- `intRange`: `min + (n mod (max - min + 1))`, where `n` is the first eight
  bytes of the MAC as a big-endian unsigned integer;
- `pick`: the element at `n mod len(list)`;
- `shuffle`: a Fisher–Yates shuffle whose `i`-th draw is `n_i mod (i + 1)`,
  with `n_i` taken from `HMAC-SHA256(id, key + "\x00" + i)`.

The derivation is written here, and pinned by fixed expected values in tests,
because `math/rand`'s sequences are not a contract this project controls, and a
manager upgrade that moved a value would move every installation's schedule at
once. The modulo bias is about `size / 2^64`, which is negligible for any list
or range a template holds.

The output reveals nothing about the id beyond what HMAC does, but the id is
public, so anyone who knows it can compute every value. The reference says so.

### 5.3 Arguments

- `min` and `max` are numbers, or strings holding integers, since parameters
  are strings: `{{ intRange "poll" 30 .Parameters.max_poll }}` works.
- A list is `[]string`, which `split`, `lines`, `.Profiles` and `.Domains` all
  give.
- An empty key, an empty list, a bound that is not an integer, and `min >
  max` are render errors naming the function and its key.

### 5.4 Building them

`funcs` takes the installation id. `Render` passes the installation's, and
`CheckSyntax` and `CheckReferences` pass the synthetic one, so every use still
builds the template one way. A render with no installation id is an error
rather than a seed of the empty string. `release verify --render-check`
renders with the synthetic id, so its output is stable from run to run.

### 5.5 The floor, checked

A configuration template that calls `hash`, `pick`, `shuffle` or `intRange`
needs `compatibility.min_manager_version` of at least 0.20.0. The check walks
each configuration template's parse tree for an identifier naming one of them,
as the domain already does for `has`. It runs in `release verify`, and when a
bundle loads, as the `owner` floor does, so a bundle built without the floor is
refused by a manager that has the functions as well as by `verify`.

`has`, `lines` and `split` are not brought under the check here. A bundle in
the field that calls them under a lower floor works on every manager from
0.15.0, and a check at load would start refusing it.

## 6. Tests

- **Values.** Fixed id and key give fixed expected values for each function,
  written into the test as literals. A thousand ids spread over `intRange 0 59`
  without a value taking more than a few percent, and the same id and key
  agree across two templates.
- **Arguments.** `intRange` includes both ends, takes a numeric string, and
  refuses a bound that is not an integer and `min > max`. `pick` and `shuffle`
  refuse an empty list, and an empty key is refused everywhere. `shuffle`
  returns every element once.
- **Verify.** `--render-check` renders the same output twice.
- **The floor.** A template calling each function under a 0.19.x floor is
  refused by `release verify` and by loading the bundle, naming the template
  and the function. Red today: the functions do not exist.
- **Import.** An imported installation renders the same values as the one it
  was exported from.

## 7. Docs

- `reference/variables.md`, "The render context": the four functions, the
  seed, that the values are public, and the floor.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- Seeding with the attestation salt, which is secret: it does not survive an
  import, so a rebuilt machine would move every value (decision 3).
- Arithmetic functions beyond `intRange`'s range.
- The two interpolating manifest fields.
- Checking the 0.15.0 floor of `has`, `lines` and `split`.

## 9. Risks

- **A value a vendor treats as secret.** It is not: the id is public. The
  reference says so where the functions are listed.
- **A vendor renames a key.** Every installation moves to a new value at the
  next render. That is the key's meaning, and the reference says to keep keys
  stable.
- **Loading reads templates.** The floor check at load reads each
  configuration template from the bundle. The files are small, and the loader
  already reads the manifest and the secret schema.

## 10. Unresolved questions

None. Each was ruled, or is an `ASSUMED` row the build may depart from.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **`intRange`'s bounds.** Both ends are included, which suits cron fields. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 2 | `ASSUMED` | **Argument types.** Bounds are numbers or strings holding integers, since parameters are strings. Lists are `[]string`, from `split`, `lines`, `.Profiles` and `.Domains`. An empty list or `min > max` is a render error. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 3 | `ASSUMED` | **The seed.** The installation id. It is public, so the values spread a fleet out but are not secret, and the docs say so. It survives an import, which the attestation salt, the secret alternative, does not. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 4 | `ASSUMED` | **The floor, enforced.** A release calling any of the four needs manager 0.20.0. `release verify` and bundle loading find the calls in the configuration templates and refuse a manifest without the floor. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 5 | `ASSUMED` | The derivation is the one §5.2 writes down, independent of `math/rand`, and pinned by literal expected values in tests, so no manager upgrade moves a value. |
| 6 | `ASSUMED` | `hash` is not seeded: the SHA-256 of its argument, in lower-case hex. |
| 7 | `ASSUMED` | **Refines decision 2.** An empty key and a bound that is not an integer are render errors too, each naming the function and its key. |
| 8 | `ASSUMED` | `funcs` takes the installation id, so the syntax check, the reference walk and the render still build a template one way. The checks use the synthetic id, and a render with no id is an error. |
| 9 | `ASSUMED` | **Refines decision 4.** The 0.15.0 floor of `has`, `lines` and `split` stays documented only: a check at load would refuse bundles that work today on every manager from 0.15.0. |
| 10 | `ASSUMED` | **Phasing.** One PR, with its docs and changelog entry. |
| 11 | `ASSUMED` | *(2026-11-29, from the plan of P1)* **Refines decision 4.** The parse-tree walk lives in `internal/domain`, beside the one for `has`, and `internal/release/load.go` reads each configuration template through the release root and calls it, since the loader cannot import the renderer. See [logs/rfc-0065-p1.md](../logs/rfc-0065-p1.md) (decision 4, attempt 1, 2026-11-29T20:14:52Z, where the check lives). |
| 12 | `ASSUMED` | *(2026-11-29, from the plan of P1)* **Refines decision 2.** `intRange`'s bounds are Go integers of any width, a `float64` with no fraction, or a string `strconv.Atoi` accepts. See [logs/rfc-0065-p1.md](../logs/rfc-0065-p1.md) (decision 2, attempt 1, 2026-11-29T20:14:52Z). |
| 13 | `ASSUMED` | *(2026-11-29, from the plan of P1)* **Refines decision 4.** The walk reads every tree a template file defines, as `CheckReferences` does, so a call inside a `define` counts. See [logs/rfc-0065-p1.md](../logs/rfc-0065-p1.md) (decision 4, attempt 1, 2026-11-29T20:14:52Z, every tree). |
| 14 | `ASSUMED` | *(2026-11-29, from the build of P1)* **Refines decision 5.** In the shuffle, `i` is written in decimal ASCII with no padding, and the draws run from `len - 1` down to 1, position `i` swapping with `n_i mod (i + 1)`. See [logs/rfc-0065-p1.md](../logs/rfc-0065-p1.md) (unlisted, attempt 1, 2026-11-29T20:18:45Z). |
| 15 | `ASSUMED` | *(2026-11-29, from the build of P1)* **Refines decision 8.** A seeded function called with no installation id is a render error naming it; a template that calls none still renders without one. See [logs/rfc-0065-p1.md](../logs/rfc-0065-p1.md) (decision 8, attempt 1, 2026-11-29T20:18:45Z). |

## 12. Phasing

- **P1 — the functions and their floor.** The four functions and their
  derivation, the floor check in `release verify` and at load, the docs and a
  changelog entry. Decisions 1–10.
  *(2026-11-29: P1 was built.)*
