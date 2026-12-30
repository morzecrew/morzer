---
title: release
icon: lucide/package
summary: The release command group — list, show, diff, new, verify, pack, build, archive, fetch, prune
---

# `morzer release`

Inspects, manages and packs release bundles.

A release is identified by `(name, version)` **plus** its content digest. The
digest is computed over every file's path, executable bit and contents, sorted —
so the same version appearing with a different digest is an error, not a
warning. That is what makes a rollback target unambiguous.

## release list

Lists installed releases, newest first, marking the roles that keep a release in
the store: `*` current, `-` previous, `+` staged by a channel poll and not yet
installed.

The release store keeps more than the running release so that `rollback --to`
has somewhere to go. How many is the manifest's `retention.releases`, which
counts the releases holding *none* of those roles — the three marked ones are
kept regardless.

## release show

```sh
morzer release show [version | bundle-dir | archive]
```

Shows a release manifest — the installed one when no version is given. A path
shows a bundle that is not installed: its directory, or the `tar.zst` archive
[`release archive`](#release-archive) writes, whose path is then reported as the
root. Each [preflight check](manifest.md#preflight) the release ships is listed
with every field it declares.

## release diff

```sh
morzer release diff <from> <to>
```

Shows what changed between two releases. Each argument is read as
[`release show`](#release-show) reads one: a version installed here, a bundle
directory, or a `tar.zst` archive.

| Section | Compared by |
|---|---|
| images | name, and the reference |
| parameters | name, and the type and default; a changed description is not listed |
| secrets | name, from the secret schema |
| compatibility | `upgrade_from`, `min_manager_version`, `rollback_safe` and the three `database_schema_*` fields |
| tasks, profiles | name; `combinable` is one entry among the profiles, its names in layering order |
| preflight | name, and the whole declaration: whether it is fatal, its timeout, command, description and remedy |
| files | path, and the SHA-256 of the contents |

Only what was added, removed or changed is listed, and a section with nothing in
it is left out. Files are compared by checksum and no text diff is shown; `--json`
adds both checksums of a changed file. The checksum list and its signature are
not compared, since they change whenever another file does. A file whose
permissions changed and whose contents did not is not listed. Of its
permissions, the bundle digest records only the owner's executable bit, so a
hook that lost it changes the digest and is still not listed.

Exits 0 whether or not anything differs.

## release new

```sh
morzer release new <dir> [--name NAME] [--vendor VENDOR]
```

Scaffolds a bundle skeleton that passes `release verify` with no edits.

| Flag | Meaning |
| --- | --- |
| `--name` | Product name. Defaults to the directory's own name, and is validated the same way `metadata.name` is — it becomes `/etc/<name>` on someone's machine. |
| `--vendor` | Who publishes this release. Left as a `TODO` when omitted. |

```text
my-product/
├── manifest.yaml         # schema modeline on line 1, version 0.0.0
├── VERSION               # 0.0.0, agreeing with the manifest
├── RELEASE.md            # declared as metadata.release_notes
├── secrets.schema.yaml
├── compose/compose.yaml
└── templates/app.yaml.tmpl
```

**A skeleton, not a product.** No image guessing, no Compose service inference,
no hook stubs. A generated bundle that pretended to know your architecture
would be work to un-write; one that verifies clean and deploys nothing useful
is honest. Every value that must change before you publish is marked `TODO`.

The version is `0.0.0` deliberately — a placeholder
[`release build`](#release-build) stamps. A scaffold that wrote `1.0.0` would
be inviting you to hand-maintain the one field the tooling owns, and `build`
refuses `0.0.0` precisely so a forgotten `--version` cannot ship it. The image
digest of all zeros and the `TODO` description are refused by `build` for the
same reason, and `verify` warns about them.

It refuses to write over anything. Scaffold into an empty directory.

## release verify

```sh
morzer release verify <path>
```

Validates a bundle's manifest, **parses every template it declares and checks
what each one names**, checks the runtime files against the manifest, and
checks its integrity, without installing anything. This is the command a bundle
vendor runs in their own CI.

The path is a bundle directory, or the `tar.zst` archive
[`release archive`](#release-archive) writes — the file that actually reaches a
customer. An archive is unpacked into a temporary directory under the limits
`init` applies, checked exactly as its directory would be, `--signing-key` and
`--digest` included, and removed afterwards.

The template pass reads templates; it does not render them. It refuses a
template that does not parse, and one that names a secret your schema does not
declare, a parameter your manifest does not declare, or a field the render
context does not have — in every branch, `{{ else }}` included. What reading
cannot follow is a name used through a dot that `range` or `with` has moved, or
inside a `define`, because only a value says what the dot is there;
`--render-check` reaches those. A clean `verify` means every name it could
follow exists, not that the templates will produce what you expect. Reading needs no
installation, no parameters and no network, which is what makes it safe to run
on every commit.

The runtime files are read too, with no Docker. A
`${<PRODUCT>_IMAGE_<NAME>}` or `${<PRODUCT>_PARAM_<NAME>}` that no image or
parameter in the manifest sets is refused, because on every machine it falls
back to whatever default the file carries and the manifest's digest pin decides
nothing. `<PRODUCT>` is `metadata.name` in capitals. So is a secret whose
`services` names a service no runtime file defines, every runtime's files,
profiles' files and every platform's included: a release with several
runtimes may name one that only some of them define.
An `include` is followed as Compose follows it, relative to the file that
includes it. One that leaves the bundle, such as a remote one, or whose path
Compose would interpolate first, is not read, so the services are not checked
for that bundle. The variables checked include those of a service another
`extends`, and those a static env file's values interpolate, unless its entry
says `format: raw`.

A release with [files for some platforms](manifest.md#files-for-some-platforms)
has its files read once for each platform it runs on that the runtime runs on,
so `quadlet` is not read for `darwin` in a release that also runs on `linux`. A runtime that runs on none of them, such as
`quadlet` in a release made for `darwin` alone, is refused when the release
declares `compatibility.min_manager_version` of `0.24.0` or later; declaring
less, it is read for each, as it was before a file could name its platforms.
A runtime narrowed by [`runs_on`](manifest.md#choosing-between-runtimes) is
read only where it runs. A release declaring `0.25.0` or later is refused a
`runs_on` naming no platform its runtime runs on, a platform in
`requirements.platforms` where none of its runtimes runs, and a profile
narrowed only to where its runtime does not run.
Each problem names the platforms it was
found on, such as `linux: …`, and one found on several is one line. Where every
platform has the same files, they are read once, and a problem names no
platform. A secret's service is the exception: it is looked for in every
platform's files at once, since `secret set` on a platform without that service
restarts the services it has.

A runtime with profiles has its files read once for each selection an
installation can make. That is the base files alone, or with one profile
outside [`combinable`](manifest.md#combinable-profiles), and each of those with
each set of the combinable ones, layered as a deployment layers them. A profile
[narrowed to some platforms](manifest.md#platforms) is read
only on those. Two profiles that never deploy together are never read together,
so a `depends_on` cycle they would make together is not refused. A defect that
only one selection has is refused, with the selection named, such as `with
profile embedded: …`. A selection whose files are the same as another's is read
once. Past 256 selections for one runtime on one platform, verify reads each
profile outside `combinable` with every combinable one, and warns that the
smaller selections went unread.

A runtime file reading `${<PRODUCT>_PLATFORM}` or
`${<PRODUCT>_ARCHITECTURE}` needs `compatibility.min_manager_version` of at
least `0.24.0`, since an older manager sets neither. `verify`, `build`, `pack`,
`push` and `archive` refuse one that declares less, in a Compose file or a
Quadlet unit. A file they cannot follow, an interpolated `include`, `extends`
file or `env_file` among them, is not checked, so while the floor is not
declared they warn that it was not, and still exit 0. The env file the manager
writes for a secret is not one of them. See
[where the release runs](variables.md#where-the-release-runs).

A [`launchd`](manifest.md#launchd) release's service files are decoded and
validated as a deployment does, so a file it would refuse for its shape is
refused here. Its variables are judged as a Compose file's are: one naming an
image or a parameter must be declared. Any other variable is set only when the
release is applied, so one read with no default and not set then is refused
there, not here. On top of the checks above, each `images` key a service runs must be declared, the release
must declare `compatibility.min_manager_version` of at least `0.24.0` and
`backup.data: none`, and no secret may declare `env`. Then `verify` reads each
such image's index, from the bundle's image layout for a bundled image and from
its registry otherwise, using the machine's registry credentials, and refuses
one that does not mark exactly one native payload for each platform and
architecture the release runs `launchd` on. This is the one check that reaches
the network, and a release declaring no native runtime makes no request.

A secret declaring [`env`](manifest.md#env) is checked against the Compose
files as well: its services must name `${<PRODUCT>_ENV_FILE_<SERVICE>}` as
their `env_file`, two services must not map to one variable, and a service's
`environment:` must not set the same variable, which would win over the file.
Each such secret also gets a warning, because `docker inspect` prints a
variable and never a file.

It matters because the alternative is worse: without it, a template with an
unterminated action passes `verify` and fails during an operator's `apply`,
part-way through a journaled operation, on a machine belonging to someone who
did not write it.

| Flag | Meaning |
| --- | --- |
| `--digest` | Expected content digest. A mismatch is an error. |
| `--signing-key` | Public key the bundle's signatures must verify against: minisign's key line, or `mldsa65:<base64>` or `mldsa87:<base64>` for a [post-quantum](#post-quantum-signatures) one. Each suite named needs a signature by one of its keys. Repeat for several. |
| `--render-check` | Also render each template against a synthetic context, for each runtime, platform and architecture the release runs on. A smoke test — see below. |

It reports **every** violation in one pass rather than the first, because a
bundle author fixing one problem should not discover the next one on the retry.
A field, parameter or secret nothing declares is reported with the declared name
it most likely meant, when one is close.

It warns, and still exits 0, about what [`release new`](#release-new) left
for you to fill in: an image pinned to the all-zero digest, and a
`metadata.description` that is still the scaffold's `TODO --`. [`release build`](#release-build)
refuses both.

It also warns, and still exits 0, when the manifest migrates with a
`runtime-service` step and declares no `database_schema_produces`. A container
cannot report the schema it leaves, so without the declaration an installation's
schema stays unknown and its schema checks are skipped; see the
[manifest reference](manifest.md#database_schema_produces-is-what-opts-a-release-into-unattended-updates).

### What `--render-check` checks, and what it does not

```sh
morzer release verify ./my-product --render-check
```

It builds a plausible render context — an installation id, a domain, the
production path layout, your declared parameters resolved, your declared
secrets — and renders every template against it.

It renders each template once for every runtime your release declares, on
every platform it runs on, and every architecture in
`requirements.architectures`, or `amd64` and `arm64` when that names none.
That way a template that branches on [where it runs](variables.md#where-the-release-runs)
is rendered down each branch. It skips what no manager runs: `darwin/amd64`,
since no manager is built for an Intel Mac, and `quadlet` on `darwin`. The
paths stay this machine's layout. A failure names where it happened, such as
`configuration[0].template (compose darwin/arm64): …`. A template failing the
same way in several places is one line naming each. When nothing is left to
render, the check fails rather than passing on templates it never rendered.
A `configuration` entry naming its platforms renders only on those, and one no
manager runs on where it names, `[darwin]` in a release declaring only `amd64`
say, fails the same way.

**The values are invented.** A template that branches on them
(`{{- if .Domains }}`) exercises only the branch they choose, so a clean render
check does not mean the template will render on a customer's machine. That is
structural rather than a maturity gap: there is no real context here, which is
exactly what lets you run this in CI. It will never become the default, and
there will never be a `--no-render-check`.

What it adds to the plain pass is what only executing a template finds: a
field used through a dot `range` or `with` moved, or inside a `define`, and a
function handed a value of the wrong type. Those fail on every machine, so
catching them on yours is free.

Two things are *not* invented, and they are why the check has teeth: secret
names come from the schema your manifest declares, and parameters from your own
`parameters:` block. A typo in either fails here.

The profiles are yours too. The check renders with your first profile in
sorted order. Where the release lists
[`combinable`](manifest.md#combinable-profiles) profiles, it renders with the
first profile outside the list and every combinable one together, the branch
an operator reaches with everything on. Then a `.Profile` left in such a
bundle fails here rather than on a customer's machine. Each runtime renders
with its own profiles, without any it
[narrows](manifest.md#platforms) away from the platform being
rendered.

A parameter you declared without a default gets an invented value that satisfies
its type, rather than the empty string an unset parameter really resolves to.
Otherwise `{{ required "choose a port" .Parameters.http_port }}` would fail the
check on a bundle that is entirely correct — the operator simply has not chosen
yet.

`--signing-key` is how a vendor checks their own signing pipeline in CI: it
needs no installation on the machine, because there is no policy to read there.
On a deployment host, the installation's trusted keys decide instead: set at
`init`, and changed with [`release trust`](#release-trust). See
[Verification](#verification).

A bundle may ship its public key as `minisign.pub`. `verify` then checks the
bundle's signature against that key too, with or without `--signing-key`, and
refuses a bundle the key did not sign. It also refuses one that ships a key and
no signature, because a bundle that ships its key declares that it is signed.
Without `--signing-key`, the check proves only that the bundle and its key
agree, and the summary says so. With it, the shipped key must be the given key
that signed, which catches a stale `minisign.pub`. The report names the shipped
key's id, and `--json` carries it as `shipped_key_id`.

The report also says what was found for each signature suite, as a
`signatures` line such as `minisign ✓, mldsa65 absent`, with or without
`--signing-key`. `--json` carries it as `signatures`, a list of `suite`,
`result` (`verified`, `unverified`, `absent` or `unavailable`) and, for a
signature that verified, `key_id`. An ML-DSA key given with `--signing-key`
requires a `PQSUMS.sigs` signed by it; see
[Post-quantum signatures](#post-quantum-signatures).

## release pack

```sh
morzer release pack <bundle-dir> [--platform linux/amd64] [--force]
```

Copies every image the manifest marks `from: bundle` out of its registry into
an OCI layout under `<bundle-dir>/images/`, then regenerates `SHA256SUMS`.

| Flag | Meaning |
| --- | --- |
| `--platform` | Which platform to select from a multi-platform image, e.g. `linux/amd64`. Defaults to whatever the registry resolves. |
| `--force` | Discard an existing `SHA256SUMS.minisig` or `PQSUMS.sigs`, which repacking invalidates, with `PQSUMS`. |

Credentials come from the ambient Docker configuration, exactly as a
`docker pull` on this machine would — so this runs on your build machine, and
your customers never need them. That is the whole point:
[bundled images](../authoring/bundled-images.md) exist so a customer can install
a release containing your private images without holding a credential for the
registry they came from.

**Idempotent.** The layout is content-addressed, so running it twice copies
nothing the second time, and re-running after adding an image adds only that
image's blobs.

### What it refuses

| Situation | Behaviour |
| --- | --- |
| No image is marked `from: bundle` | Refused. There is nothing to pack, and silently succeeding would suggest there was. |
| An image cannot be resolved or copied | Refused, and **`SHA256SUMS` is not regenerated** — so the half-populated tree fails `release verify` until a later pack completes. |
| The registry serves a different digest than the manifest pins | Refused, naming both. This is the check that makes a bundle's provenance mean anything. |
| An existing `SHA256SUMS.minisig` | Refused unless `--force`, which **deletes** it. A signature over a list that packing is about to invalidate is the exact failure the chain exists to prevent. |

On a partial write: `pack` writes in place, so a failure on the fourth image
leaves the first three copied. Blobs are content-addressed, so what that leaves
is *orphans* rather than corruption — and because the checksum list is
regenerated only after every image succeeds, the tree fails `release verify`
until a later pack finishes. A pack refused by the checks that follow the
checksum list puts back the `SHA256SUMS` it found, or removes the one it wrote,
so the same holds there. Staging the whole layout to make a stronger promise
would double the disk for a multi-gigabyte bundle.

### Platform selection

A registry reference may resolve to a multi-platform index. `--platform` picks
one; the default is whatever the registry resolves for this machine, which is
least surprising for a vendor building on the architecture they ship and wrong
for one cross-building on arm64 for amd64 customers.

If you pin a multi-platform *index* digest and then select a platform, the copy
resolves to a per-platform manifest whose digest is not the one you pinned, and
`pack` refuses rather than quietly bundling an image the manifest does not
describe. Pin the digest you actually want to ship.

## release build

```sh
morzer release build <bundle-dir> [--force]
```

Writes `SHA256SUMS` over every file in the bundle, then verifies the result the
same way `verify` does.

| Flag | Meaning |
| --- | --- |
| `--version` | Version to stamp into `manifest.yaml` **and** `VERSION`. |
| `--version-from-git` | Derive it from the last commit that changed the bundle directory, counted from the nearest tag: `<next-patch>-dev.<distance>.g<sha>`, or the tag itself when the tag already holds the bundle. Mutually exclusive with `--version`. |
| `--allow-dirty` | With `--version-from-git`, permit uncommitted changes in the bundle directory; the version gains a `.dirty` identifier. |
| `--force` | Discard an existing `SHA256SUMS.minisig` or `PQSUMS.sigs`, which regenerating the list invalidates, with `PQSUMS`. |

With neither version flag, the manifest's own version is used and nothing is
stamped — except `0.0.0`, which is refused. It also refuses a manifest still
carrying the scaffold's all-zero image digest or `TODO` description. See
[Versioning](../authoring/publishing.md#versioning) for the scheme and why the
patch is bumped.

Stamping edits the manifest's `version:` line in place rather than re-encoding
the document, so comments and key order survive, and the result is re-parsed
before the command returns. A manifest whose `metadata.version` cannot be
located unambiguously — a flow-style mapping, say — is refused rather than
guessed at.

Writes **in place** — the bundle directory is modified. Copying a tree whose
`images/` layout may be tens of gigabytes to protect a checksum file is a poor
trade, so there is no `--out`. A build refused by the checks that follow the
checksum list puts back the `SHA256SUMS`, `manifest.yaml` and `VERSION` it
found, and removes a `SHA256SUMS` that was not there, so a refused tree never
looks built.

The manifest is validated *before* anything is written. A checksum list over a
broken tree is evidence that the tree is exactly as broken as it is, signed and
shipped.

A bundle that already carries a signature is refused: regenerating the list
necessarily invalidates any signature over it. `--force` **deletes** the
signature rather than building around it — keeping one that no longer verifies
produces a bundle that fails on the customer's machine for a reason the vendor
cannot see from their own tree. A [`release sign`](#release-sign)ed bundle's
`PQSUMS.sigs` counts as one: the build re-lists `SHA256SUMS` and not `PQSUMS`,
so a changed file would leave the two lists disagreeing. `--force` removes
`PQSUMS` with it.

## release sign

```sh
morzer release sign <bundle-dir> --key FILE [--key FILE]...
```

Signs a built bundle with your ML-DSA key, and with your minisign key when
given it, writing four files in this order:

1. `PQSUMS`, in `SHA256SUMS`'s format, listing every file but `SHA256SUMS`,
   `PQSUMS` and their signatures.
2. `PQSUMS.sigs`, a [signature file](#post-quantum-signatures) over `PQSUMS`,
   one signature per ML-DSA key, with the context `morzer-release`.
3. `SHA256SUMS` again, now listing `PQSUMS` and `PQSUMS.sigs` too.
4. `SHA256SUMS.minisig` over that list, when a minisign key is given.

A manager before 0.24 checksums `PQSUMS` and `PQSUMS.sigs` like any other file
and checks the minisign signature as it always has.

| Flag | Meaning |
| --- | --- |
| `--key` | A key to sign with: an ML-DSA key from [`release key generate`](#release-key-generate), or your minisign secret key, unencrypted. Give it once per key. One ML-DSA key or more is needed, up to four, and one minisign key at most. Each file's first line says which kind it is. |
| `--dry-run` | Read the keys and check the bundle, and write nothing. |

It signs only a bundle whose `SHA256SUMS` matches its files, with `PQSUMS`
agreeing when there is one, so run it on the tree `release build` just built.
Before returning it verifies the bundle as `release verify` does with each
key's public half as `--signing-key`, and, given a minisign key, against the
`minisign.pub` the bundle ships. A refusal after the first write puts back
every file it found and removes the ones it added, so a refused bundle is as
it was.

Without a minisign key, `SHA256SUMS` is left with no minisign signature: sign
it by hand afterwards with `minisign -Sm`, which is how a key with a password
signs. `--json` carries `root`, `written`, the files in the order written, and
`signatures`, each key's `file`, `suite` and `key_id`.

### What it refuses

| Situation | Exit |
| --- | --- |
| No `--key`, only a minisign key, two minisign keys, more than four ML-DSA keys, or no file at a key's path | 2 |
| A key file that is neither a minisign secret key nor an ML-DSA key, or a minisign key with a password | 6 |
| No `SHA256SUMS`, or one that does not match the bundle's files or its `PQSUMS` | 2 |
| A `SHA256SUMS.minisig` with no minisign key given, since the new list would leave it over the old one. Nothing is written | 2 |
| A result that does not verify, such as a shipped `minisign.pub` that is not the minisign key given | 2 |

## release key generate

```sh
morzer release key generate <path>
```

Writes a new ML-DSA-65 key to `<path>`, created `0400`, and prints its public
half as one line, `mldsa65:<base64>`: the line your users give
[`release trust add`](#release-trust) and your CI gives `release verify
--signing-key`. `--json` carries `public_key`, `path` and `suite`.

The file is one line, `mldsa65-seed:<base64>`, the key's 32-byte seed. A path
that exists is refused, exit 2: a key replaced is every signature it made
broken. Keep it where your release pipeline signs. Your minisign key is still
`minisign -G`'s to make, or `minisign -G -E`'s with minisign 2.

The list is written in the archive's entry order, and the checksums are bare
hex, so `sha256sum -c SHA256SUMS` reads it without this tool.

## release archive

```sh
morzer release archive <bundle-dir> [-o FILE]
```

Packs a bundle directory into the `.tar.zst` every transport reads, after
checking it the same way `verify` does. Writes
`<name>-<version>.tar.zst` beside the bundle unless `-o` says otherwise.

| Flag | Meaning |
| --- | --- |
| `--output`, `-o` | Where to write the archive. Defaults to `<name>-<version>.tar.zst` beside the bundle directory. It must be outside the bundle and end in `.tar.zst` or `.tzst`. |

This is the last of the three steps that publish a release:

```sh
morzer release build   ./my-product
minisign -Sm ./my-product/SHA256SUMS
morzer release archive ./my-product
```

Signing sits in the middle, and that is why these are separate commands rather
than one. The signature is a file *inside* the bundle — a sibling file would not
survive being packed and unpacked — so it has to exist before the bundle is
packed. It is minisign's, or [`release sign`](#release-sign)'s, which runs where
your release pipeline holds its keys and never on a deployment host.

### What it refuses

| Situation | Behaviour |
| --- | --- |
| No `SHA256SUMS` | Refused. Archiving an unsummed tree produces a bundle the completeness rule cannot be applied to. |
| `SHA256SUMS` does not match the tree | Refused, by the same check `verify` runs. |
| `SHA256SUMS.minisig` older than `SHA256SUMS` | Refused. A signature over a tree that has since changed is the exact failure the chain exists to prevent. |
| A `minisign.pub` that did not sign the bundle, or one shipped with no signature | Refused, as `verify` refuses it. A bundle that ships its key declares that it is signed, so the warning below does not apply to it. |
| No signature at all | **Warned, not refused.** Whether a signature is required is the operator's policy (`policy.require_signature`), and an unsigned bundle is legitimate for a vendor whose customers do not require one. |
| `-o` points inside the bundle | Refused. The archive would be a file the bundle contains and its own `SHA256SUMS` does not list. |
| `-o` does not end in `.tar.zst` or `.tzst` | Refused. The archive is always zstd, and sources recognise one by that suffix: a `.tar.gz` would be a file no source reads. |
| More than 20,000 files and the directories they sit in, a path more than 64 components deep, or a name longer than 255 bytes | Refused, naming the figure and the limit. Every manager refuses to install such an archive, and `bundle.uncompressed_size` raises neither limit. |

### Entry order is part of the format

The archive is written in a fixed order, and it is a property of a morzer
release archive rather than an implementation detail:

| # | Entry | Why here |
| --- | --- | --- |
| 1 | `manifest.yaml` | A reader sizes its extraction budget from the manifest before extracting anything else, which works only while it arrives first. |
| 2 | `VERSION` | Tiny, and lets a reader confirm identity from the first two entries. |
| 3 | `SHA256SUMS`, `SHA256SUMS.minisig` | The integrity evidence, available before the bytes it covers. |
| 4 | Everything else, `images/` last | The large content, extracted under a budget that is by now known. |

Within each of those four ranks, entries are sorted by their relative path.
The ranks exist for the budget read; the sort exists for reproducibility, and
neither substitutes for the other — directory traversal order is not specified
by any filesystem, so without the sort two archives of one tree could differ in
entry order alone.

If you roll your own `tar`, put `manifest.yaml` first.

### Reproducibility

Two archives of the same tree are byte-identical. Ownership is normalised to
uid/gid 0 with no owner names, the mode is reduced to the executable bit —
the only permission a release depends on and the only one the content digest
records — and every entry carries one timestamp, resolved in this order:

1. `SOURCE_DATE_EPOCH`, when set. The reproducible-builds convention wins where
   it is expressed. A value that is not a Unix timestamp is refused rather than
   ignored: a pipeline that sets the variable is asking for a specific time, and
   silently substituting a different one produces an archive that is
   reproducible by accident.
2. The commit date of the repository the bundle sits in, when there is one.
   `build` and `archive` are separate commands and nothing in a bundle records
   how its version was resolved, so this is the fact `archive` can actually
   observe — and it gives the same answer for the case the step exists for.
3. The epoch — a timestamp that is obviously not a build time, rather than one
   that looks like a real date and is not.

None of this changes the bundle's identity. The content digest covers contents,
paths and the executable bit, not timestamps, so normalising them changes the
archive's bytes and not the release's digest.

## release push

```sh
morzer release push <archive> oci://<registry>/<repository>[:<version>] \
    [--channel TAG]... [--signing-key KEY]... [--tag-images PREFIX]...
```

Publishes the archive `archive` wrote to an OCI registry, as the single-layer
artifact the [OCI source](#from-an-oci-registry) reads, then moves each
`--channel` tag to it. The version comes from the archive's manifest. A tag on
the reference is optional, and when given it must equal that version: the
registry's tags are read back as versions, so a tag naming another one would
have `update --check` offer a version the bundle does not carry.

| Flag | Meaning |
| --- | --- |
| `--channel` | A tag to move to the version once it is in place. Repeat for several; they move in order, and the first failure stops the rest. |
| `--signing-key` | A public key the bundle's signatures must verify against, minisign's or a [post-quantum](#post-quantum-signatures) one. Repeat for several. Without it, a missing signature is warned about, as `archive` does. |
| `--tag-images` | A repository prefix. Each image the release pulls from a registry under it is tagged before the version is written; see [Tagging the images it pins](#tagging-the-images-it-pins). Repeat for several. |
| `--dry-run` | Run every check and every registry read, write nothing, and refuse what the push would refuse. |

Before anything is sent, the archive is extracted the way an installation
extracts it, then checked as `verify` checks a bundle: providers, templates,
`SHA256SUMS`, a shipped `minisign.pub`, and the signature under
`--signing-key`. Credentials are the ones
`docker login` stored; a loopback registry is reached over HTTP, as with
`fetch`.

### A version already published

| The registry has the version | Result |
| --- | --- |
| No | Pushed. |
| Yes, with the same layer bytes | Already published: nothing pushed, exit 0, channels still move. |
| Yes, and its `dev.morzer.bundle.digest` annotation names another content digest | Refused, exit 2. Nothing pushed, no channel moved. |
| Yes, otherwise | The layer is pulled and its content digest computed. The same digest is already published; a different one is refused. |

Exit 0 on the same content is what lets a pipeline converge: if a channel move
fails after the push, running the same command again moves the channel. The
annotation is only trusted to refuse — anyone who can push can write it, so it
never makes push accept different content.

The existence check is not atomic: a registry has no conditional tag write, so
two pipelines pushing the same version at once can both pass it. Push from one
pipeline per repository at a time. If the version tag no longer names what this
push confirmed by the time the channels move, push moves none and exits 2.

### Tagging the images it pins

A release pins each image by digest, and a digest is not a tag, so a registry
whose retention deletes untagged images can delete one a published release
still needs. `--tag-images` tags them first:

```sh
morzer release push demo-1.3.0.tar.zst oci://registry.example/demo/bundle \
    --tag-images registry.example/demo
```

Each image the release pulls from a registry, and whose repository is under one
of the prefixes, is tagged `morzer-<product>-<version>-<digest>` in its own
repository. A `+` in the version is written as `_`, and `<digest>` is the first
12 hex digits of the pinned digest. The tag names the pinned digest as it is,
an index or a single manifest, so the image does not change.

| Image | Result |
| --- | --- |
| `from: bundle` | Not tagged: the bundle carries its bytes. |
| Its repository is not under a prefix | Not tagged. |
| The tag already names the pinned digest | Already tagged. Nothing is written. |
| The tag does not exist | Tagged. |
| The tag names another digest | Refused, exit 2. The tag is not moved. |
| The registry no longer has the pinned digest | Refused, exit 2: no installation can pull it. |

A prefix matches at a `/`, so `registry.example/demo` takes
`registry.example/demo/api` and not `registry.example/demo-old/api`. It is
matched against the repository with its registry host, as Docker spells it:
`vendor/api` is `docker.io/vendor/api`. Push cannot tag images on Docker Hub,
so a prefix that selects one is refused.

Images are tagged in name order once the version is found to be new or already
published, and before anything of the bundle is written. The first failure
stops the rest, and no channel moves. A version this push writes therefore
always has its images tagged, and the first line reads `did not push` when one
was not. A version already published keeps its bundle. Fix the cause and run
the same command again: images already tagged count as tagged.

Credentials are the ones `docker login` stored for each image's registry, and
push needs write access to every repository it tags in. `--dry-run` resolves
every tag and writes none.

`--json` carries `images`, each with `name`, `reference` and a `status`:
`tagged`, `already-tagged`, `skipped` with its `reason`, `failed` with its
`error`, or `not-tried` after an earlier failure. Each image a prefix selects
also carries its `tag`. Without `--tag-images` there is no `images`.

### The two digests

```text
pushed demo 1.3.0 to oci://registry.example/demo/bundle:1.3.0
  manifest  sha256:5f1c…  pin with oci://registry.example/demo/bundle@sha256:5f1c…
  content   sha256:bcca…  give customers: morzer update --digest sha256:bcca…
  channel stable  -> 1.3.0
```

| Digest | What it is | Use it for |
| --- | --- | --- |
| manifest | The registry's identity for the artifact. It carries the time it was pushed, so it is not the bundle's identity. | Pinning: `oci://…@sha256:`. |
| content | The bundle's [content digest](#verification), the same whichever transport delivers it. | `update --digest`, and your release notes. |

Never compare one with the other. `--json` carries both, as `manifest_digest`
and `content_digest`, beside `version`, `reference`, `published` (false when
already published), `dry_run`, and `channels`, each with `name`, `moved` and
the `error` that stopped it. When a channel move fails, the error and this
result arrive together.

Moving a channel to a version older than the one it points at warns and moves
it anyway, when the channel's manifest names its version — a push writes that
annotation, and an artifact pushed by hand has none. Machines already on the
newer version do not follow a channel backwards.

### What it refuses

| Situation | Exit |
| --- | --- |
| A reference that is not `oci://`, names a digest, or names a tag other than the archive's version | 2 |
| A channel named like a version, such as `--channel 1.4.0`, or one that is not a valid tag | 2 |
| A directory, or a file that is not a `.tar.zst` | 2 |
| An archive over 512 MiB, more than an installation pulls from a registry | 2 |
| An archive `verify` would refuse, or a signature that does not verify under `--signing-key` | 2 |
| The version already published with different content | 2 |
| A `--tag-images` prefix with a scheme, a tag or a digest, or one that selects no image | 2 |
| A selected image on Docker Hub, or an image tag over 128 characters | 2 |
| A channel spelled as the tag an image gets, when the bundle is pushed to that image's repository | 2 |
| An image tag that names another digest, or a pinned image the registry no longer has | 2 |
| The registry refuses the credentials | 2 |
| The registry cannot be reached, or fails | 7 |

## release index

```sh
morzer release index oci://<registry>/<repository>:<channel> --key FILE \
    [--key FILE] [--valid-for DURATION]
```

Signs a statement of which release a channel points at, and until when, and
publishes it beside the channel under the tag `<channel>.index`. A channel that
stops moving looks the same whether nothing was released or someone froze it
on an old release, and the index's expiry is what tells the two apart.
A machine that follows the channel and pins your key checks it on every poll,
as [updating](../operating/updating.md#a-channel-that-stops-moving) describes.
How to keep one fresh is in the
[publishing guide](../authoring/publishing.md#signing-the-channels-index).

The release is the bundle the channel tag points at when the command runs. It
is pulled and named by its [content digest](#verification), never the
manifest digest. The index is `index.json`:

```json
{
  "schema": 1,
  "channel": "stable",
  "sequence": 1793260800123,
  "issued_at": "2026-10-29T08:00:00Z",
  "expires_at": "2026-11-05T08:00:00Z",
  "release": {
    "version": "1.3.0",
    "digest": "sha256:bcca96e8020143562b3040e9c443f36ae57d8e2594c59b7f2499902416b211c5"
  }
}
```

| Flag | Meaning |
| --- | --- |
| `--key` | The minisign secret key your bundles are signed with. It must have no password: a scheduled re-sign has no one to type it. Given again with an ML-DSA key from [`release key generate`](#release-key-generate), up to four, it also signs `index.json.sigs`. Each file's first line says which kind it is. |
| `--valid-for` | How long the index stays valid, at least `1m`. Default `168h`. |
| `--dry-run` | Pull, check and sign, and push nothing. |

The sequence is the issue time in milliseconds. If the index already under the
tag is signed by this key and has a sequence at least as high, the command
refuses, since a machine that accepted that index would refuse this one as a
replay. An index under the tag that this key did not sign, that names another
channel, or that is not an index, does not count: it is replaced, with a
warning naming why. Anyone who can push to the repository can write the tag, so
an index planted there with a high sequence cannot stop you re-signing. A read
of the tag that the registry refuses stops the command, since it says nothing
about what is there.

The artifact has type `application/vnd.morzer.channel.index.v1` and two
layers, and may carry a third:

| Layer | Media type |
| --- | --- |
| `index.json` | `application/vnd.morzer.channel.index.v1+json` |
| `index.json.minisig` | `application/vnd.morzer.channel.index.v1.minisig` |
| `index.json.sigs` | `application/vnd.morzer.channel.index.v1.sigs` |

Each layer is read up to 64 KiB. The third, optional, holds ML-DSA signatures
over `index.json`, in the [signature file](#post-quantum-signatures) format
with `purpose` `channel-index` and the context `morzer-channel-index`. A
follower checks it after the minisign signature, against its trusted ML-DSA
keys: a set that is malformed, or whose signatures verify against none of the
trusted keys of their suite, refuses the index, and the one accepted before
stands. With no trusted key of its suite the minisign signature decides. A
manager before 0.24 skips the layer by its media type. `release index` writes
it when given an ML-DSA key. `--json` carries `channel`, `reference`,
`sequence`, `issued_at`, `expires_at`, `release` with its `version` and
`digest`, `key_id`, the minisign key's, `signatures`, each key that signed with
its `file`, `suite` and `key_id`, `manifest_digest`, and `replaced` when an
index was replaced, with the reason.

### What it refuses

| Situation | Exit |
| --- | --- |
| A reference that is not `oci://`, names no tag, names a digest, a version, or a tag ending in `.index` | 2 |
| No `--key`, no file at a key's path, no minisign key among them, two minisign keys, more than four ML-DSA keys, or `--valid-for` under `1m` | 2 |
| A key with a password, or a file that is neither a minisign secret key nor an ML-DSA key | 6 |
| A sequence not higher than the index this key already signed under the tag | 2 |
| No artifact under the channel tag, or a bundle there that does not extract | 2 |
| The registry refuses the credentials | 2 |
| The registry cannot be reached, or fails | 7 |

## release fetch

```sh
morzer release fetch <ref>
morzer release fetch ./demo-1.3.0.tar.zst
```

Fetches a release bundle into the release store, verifies it, and leaves it
inactive. `update --to <version>` installs it afterwards.

## Where bundles come from

A reference's scheme selects the source that handles it. This build supports:

| Reference | Meaning |
| --- | --- |
| `./bundle`, `/opt/x/releases/1.2.0` | An unpacked bundle directory. |
| `./demo-1.3.0.tar.zst`, `.tzst` | A zstd-compressed tar archive. |
| `file:///abs/path` | Either of the above, spelled explicitly. On Windows, `file:///C:/path`. |
| `https://host/demo-1.3.0.tar.zst` | An archive published over TLS. |
| `oci://registry.example/demo/bundle:1.3.0` | An OCI artifact in a registry. |

Plaintext `http://` is refused outright — fetch the bundle out of band and pass
a path. A reference whose scheme this build has no adapter for is refused by
name, listing the ones it does have.

**A bundle fetched over HTTPS or from a registry may be at most 512 MiB** as it
arrives: the compressed archive, before the [extraction
budget](#the-extraction-budget) applies to what it expands to. The cap is fixed
in this build. A larger bundle — in practice one that carries its own container
images — is copied to the machine some other way and installed from a path,
where only the extraction budget applies.

### Over HTTPS

TLS is not optional, and **a redirect may not leave it**. A server that answered
an `https://` request with a redirect to plaintext would route around the
refusal above at exactly the moment it matters, so the redirect is refused and
the chain is bounded.

A response body is capped while it is being read rather than trusted to match
its `Content-Length` — that header is a claim by the same server sending the
body. A 5xx or 429 is retried a few times, because a mirror restarting during a
deploy is ordinary; a 404 or a 401 is not, because repeating a request the
server answered definitively only delays the same answer.

An untrusted certificate is named as one rather than retried:

```text
error: the TLS certificate for https://releases.internal/demo.tar.zst is not
       trusted by this machine
hint:  install the issuing CA, or fetch the bundle out of band and install it
       from a path. There is no option to skip verification.
```

**There is no flag to skip verification, and there will not be.** A bundle
fetched over a connection nothing authenticated is a bundle from nobody in
particular, and a `--insecure` that existed would be reached for at exactly the
moment it should not be.

**A server that wants a credential gets the one configured for it**, and no
other. Store the vendor's token, or their `user:password`, as a secret, and name
the server and the secret with [`release source add`](#release-source):

```sh
morzer secret set vendor_download_token
morzer release source add https://downloads.vendor.example --bearer --secret vendor_download_token
```

Every request to that server sends it, each hop of a redirect included, and
nothing else does:

- **A credential goes only to the authority it names**, over TLS. The host is
  compared ignoring case and the port after both sides default to 443, so an
  entry for `downloads.vendor.example` is not sent to
  `cdn.downloads.vendor.example`, nor to `downloads.vendor.example:8443`.
- **A redirect away from the server carries nothing.** A vendor whose server
  redirects to a CDN that wants the token needs an entry for the CDN too; one
  that redirects to signed URLs needs none.
- **A refusal names the secret, never its value.** A 401 or 403 from a configured
  server says which secret it was sent; from a server with none configured, the
  hint says how to configure one.

A password typed into the reference, `https://user:token@host/…`, still works
and is sent as basic authentication to that host. It is on the command line and
in shell history while it does, so `update`, `release fetch` and `init` warn
about it. When the server also has an entry, the entry's credential is sent and
the password is not. `init` takes a credential for the release it installs from
with `--source-secret-file`; see [the command reference](commands.md#init).

### From an OCI registry

```sh
morzer release fetch oci://registry.example/demo/bundle:1.3.0
morzer release fetch oci://registry.example/demo/bundle@sha256:…
```

The bundle is one layer of an OCI artifact, published with the media type
`application/vnd.morzer.release.bundle.v1.tar+zstd` — which is how
[`release push`](#release-push) publishes it. An artifact with a single
layer is taken whatever its type; with several, the media type is what selects
the bundle rather than a guess at ordering.

**A reference with no tag or digest is refused.** A bare repository resolves to
whatever `latest` points at today, which is the thing content-addressed identity
exists to prevent.

Credentials come from the ambient Docker configuration, so an operator who has
run `docker login` for the registry their *images* come from does not log in
again for the bundle that pins those images. Nothing is stored by the manager.

The configuration is found where the `docker` CLI finds it:
`$DOCKER_CONFIG/config.json`, or else `.docker/config.json` in the home
directory of the user the manager runs as, from the password database when
`HOME` is unset. The systemd units run as root with no `HOME`, so a channel the
update timer follows reads `/root/.docker/config.json`: log in as root
(`sudo docker login registry.example`).

`morzer update --check <ref>` against an `oci://` reference reads the
repository's version tags and reports the newer releases this installation could
install. Of the remote transports a registry is the only one that can — a URL
has no index — and tags that are not versions, like `latest`, are skipped rather
than offered as something to install by number. On the machine itself, a
directory holding one release directory per version is listed the same way. `release list` lists what is installed on this
machine, never a repository.

!!! note "What the registry proves, and what it does not"

    Both the manifest and the layer are checked against the digests the registry
    itself advertises, so a registry serving different bytes than it named is
    refused. That is a weaker claim than it sounds: it says the registry was
    self-consistent, not that the bundle is the vendor's. The bundle's own
    content digest and its signature are what answer that.

**The shape a bundle arrives in does not change its identity.** A directory and
its archive produce the same content digest, so a digest recorded from one
verifies the other. That is asserted by a test comparing every source against
the same bundle, because pinning a release would otherwise mean pinning a
transport too.

### The extraction budget

Extraction happens **before** the signature is checked — a bundle is written to
disk, then verified — so the extraction limits are the only thing standing
between a hostile archive and the disk, and the signature cannot be the
mitigation because it comes afterwards.

The default ceiling is 2 GiB in total and 1 GiB per file, which a bundle
carrying container images cannot live within. Such a bundle raises its own by
declaring what it expands to:

```yaml title="manifest.yaml"
bundle:
  uncompressed_size: 12GiB
```

Three rules, and each is the answer to a way of getting this wrong:

- **The archive must begin with `manifest.yaml`.** That is where the
  declaration lives, and it has to be readable before the bytes it bounds.
  `release archive` guarantees the order; an archive that does not honour it is
  **refused**, not quietly given the default ceiling — a fallback would make the
  ordering advisory, and an advisory guarantee decays.
- **A declaration may only ever lower the ceiling.** The effective limit is
  `min(declared, hard cap)`, where the hard caps are **50 GiB total and 5 GiB
  per file**. The declaration is made by the same unverified bytes the guard
  bounds, so a budget that could raise the ceiling is one an attacker sets. A
  bundle needing more than the cap is refused; raising the cap is a change to
  morzer, made once, in the open.
- **Absent means the default, not unbounded.** A missing field must never be the
  permissive reading of anything that gates untrusted bytes.

A declaration smaller than the default is honoured as the stricter bound you
asked for: an archive that exceeds its own declared size is refused. And before
anything is written, the declared ceiling is checked against free disk space, so
a bundle too large for the machine is a clean refusal rather than a full
filesystem.

### What extraction refuses

An archive is the largest attack surface here: a format chosen by whoever
produced the bundle, unpacked onto the host as root before anything in it has
been verified as safe to run. Refused, always:

- **Entries that escape the destination** — `../`, absolute paths. Extraction
  goes through a syscall-level root, so this fails at the kernel rather than at
  a string check somebody has to get right.
- **Symlinks and hardlinks.** The classic escape is a link out of the
  destination followed by a write through it.
- **Device nodes, FIFOs, sockets** — anything that is not a regular file or a
  directory.
- **More entries, a larger file, or a larger total than the limits allow**,
  enforced *during* extraction. A decompression bomb has to be refused while it
  is being written; noticing once the disk is full is noticing too late.

Permissions are normalised to `0755` or `0644`. The executable bit survives
because a hook must be able to run and the digest records it; nothing else about
a vendor's umask is carried onto your machine.

## Verification

Two independent checks, and a bundle failing either is refused.

| Check | Question it answers |
| --- | --- |
| **Checksum** | Is this the artifact that was pinned, and does every file match — and appear in — the `SHA256SUMS` the bundle ships? |
| **Signature** | Did a key this installation trusts sign that `SHA256SUMS`? |

They compose rather than replace one another, and neither is sufficient alone: a
signature covers `SHA256SUMS`, so on its own it cannot see a hook edited without
its checksum entry being edited too. Together, the chain runs
signature → `SHA256SUMS` → every file, and every link is checkable by hand with
`minisign -Vm` and `sha256sum -c`.

A signed bundle contains:

```text
release/
├── SHA256SUMS           # one line per file
├── SHA256SUMS.minisig   # detached minisign signature over it
├── minisign.pub         # optional: the vendor's public key
└── ...
```

The signature travels **inside** the bundle so it survives being packed into an
archive and unpacked again. A sibling file would not. A shipped `minisign.pub`
is listed in `SHA256SUMS` like any other file, so the signature covers it. No
installation trusts it: [`release verify`](#release-verify), `archive` and
`push` check that it signed the bundle, so the key a vendor ships is the one
they sign with.

The keys are set per installation, at `init`:

```sh
morzer init --require-signature \
    --signing-key RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3
```

and changed afterwards with [`release trust`](#release-trust). They are recorded
under `policy` in the installation's state and shown in `installation.yaml`,
which is a report: editing it changes nothing. Keys live with the
installation and never with the release: a bundle naming the key allowed to sign
it would be a bundle authorising itself.

!!! warning "Signing proves provenance, not safety"

    A verified signature says the holder of that key published this bundle. It
    says nothing about whether the bundle is safe to run — hooks execute as root
    on your host either way. Signature verification narrows *who* can hand you a
    release; it does not narrow what a release can do.

minisign rather than cosign: cosign as a library assumes a transparency log and
an OIDC identity a self-hosted vendor may not have, while a minisign key is one
base64 line an operator can paste into a config. A deployment host only ever
verifies. The commands that sign, [`release sign`](#release-sign) and
[`release index`](#release-index), run in a vendor's release pipeline, where
the signing key belongs, and never on a deployment host.

### Post-quantum signatures

A bundle may carry ML-DSA signatures beside its minisign one, in two files a
manager before 0.24 checksums like any other and never reads.
[`release sign`](#release-sign) writes them:

```text
release/
├── SHA256SUMS           # lists PQSUMS and PQSUMS.sigs too
├── SHA256SUMS.minisig
├── PQSUMS               # SHA256SUMS's format: every file but these four
├── PQSUMS.sigs          # ML-DSA signatures over PQSUMS
└── ...
```

Each list is checked against the files on its own, and with its `PQSUMS` and
`PQSUMS.sigs` lines set aside, `SHA256SUMS` must name exactly the files
`PQSUMS` names, with the same digests, so neither can vouch for a file the
other does not. A bundle with `PQSUMS.sigs` and no `PQSUMS`, or with either and
no `SHA256SUMS`, is refused. Both lists are read up to 4 MiB, and `release
build` refuses to write a `SHA256SUMS` longer than that.

`PQSUMS.sigs` is JSON, at most 64 KiB and four signatures:

```json
{
  "format": "morzer.signatures/v1",
  "purpose": "release",
  "signatures": [
    {"suite": "mldsa65", "key_id": "faada7f4f7dec83d", "signature": "<base64>"}
  ]
}
```

Each signature is over `PQSUMS`'s bytes, with the context `morzer-release`,
in standard base64 and exactly its suite's length. `key_id` is the first 16
hexadecimal digits of the SHA-256 of the suite's name, a zero byte and the
public key. A field this manager does not know, a suite it does not know, or
two signatures by one key make the file malformed. An `slhdsa-sha2-256s`
signature is read and reported `unavailable`: this manager has no verifier for
it.

An installation trusts an ML-DSA key as `mldsa65:<base64>` or
`mldsa87:<base64>`, given to [`release trust add`](#release-trust) or
`--signing-key`, beside its minisign key:

| `PQSUMS.sigs` | No trusted key of its suite | A trusted key of its suite |
| --- | --- | --- |
| Absent | Installs | Refused where a signature is required; installs otherwise |
| A signature by a trusted key verifies | — | Installs |
| None verifies | Installs, reported `unverified` | Refused |
| Malformed | Refused | Refused |

[`release verify`](#release-verify) and `push` are stricter about their own
`--signing-key`: a key of a suite the bundle carries no signature of is
refused, so a vendor's CI fails when the post-quantum step did not run.

A required signature is a minisign one, and one of each other suite the
installation trusts a key of. With an ML-DSA key trusted, `init` and `update`
refuse a bundle that has no `PQSUMS.sigs`, or no signature of that key's suite
in it, which is what a forger of the minisign signature would leave. If the
vendor no longer signs with ML-DSA, remove the key with `release trust remove`.
`--require-signature`, `update.auto_apply` and `sync.allow_release` still need
a trusted minisign key, `init` refuses a required signature given only ML-DSA
keys, and `release trust remove` keeps the last minisign key.

## release ingest

```sh
morzer release ingest
```

Loads the images the installed release carries into the local image store. No
arguments: it acts on the release that is current, because that is the one a
deployment is about to run.

Nothing here touches the network. The manager serves the release's
`images/` layout to the container runtime over `127.0.0.1`, read-only, for the
length of the command, and the runtime pulls each image out of it — a real
registry pull, so the runtime verifies every blob it fetches against the digest
the manifest names.

**You rarely run this.** `init` and `update` run the same step, so a release
installed the ordinary way arrives with its images already loaded. It exists for
the case where they are not: a machine whose image store was pruned, a runtime
that was reinstalled, a converge that refuses with

```text
images the bundle carries are loaded
  1 of 1 bundled image(s) are not in the local image store: registry.example/demo/app
  → run `morzer release ingest` to load them out of the bundle
```

**Idempotent.** An image already present is not read again, so re-running after
a partial failure costs nothing for the images that succeeded.

### What it refuses

| Situation | Behaviour |
| --- | --- |
| The release bundles no images | Not an error. It says so and does nothing. |
| A blob whose bytes are not what the layout's index claims | Refused, naming the blob and the digest it actually hashes to. The runtime is what rejects the bytes; the manager is what tells you which ones. |
| The runtime has no local image store | Refused. A release marking images `from: bundle` will not find them anywhere else. |
| The runtime cannot reach this machine's loopback | Refused. A daemon on another host — a remote `DOCKER_HOST` — cannot pull from a server bound to this one, and there is no fallback behind it. |

### What it leaves behind

An image that travelled in the bundle ends up named
`<repository>:morzer-sha256-<digest>` rather than the `name@sha256:…` the
manifest pins:

```text
$ docker images
REPOSITORY                  TAG                          IMAGE ID
registry.example/demo/app   morzer-sha256-0000000000…    a1b2c3d4e5f6
```

That tag is the manager's, and it is not a cosmetic choice. A container runtime
records the repository it *pulled* an image from, and nothing can add a digest
reference for a repository it never contacted — `docker tag` refuses outright:
`refusing to create a tag with a digest reference`. So a bundled image cannot
answer to the reference its manifest pins, and Compose has to be given a name
that resolves.

The digest stays the identity. It is what the signature covers, what
`release show` reports, and what the tag is derived from — which is also why the
tag is the same on every machine and every run.

Because the tag is derived rather than invented, `apply` **refuses** rather than
pulls when a bundled image is missing. A tag is mutable; if a registry happened
to serve that name, a missing image would let a digest-pinned deployment
converge on bytes nobody verified.

## release prune

Removes old releases beyond the retention policy. The running release and the
one before it are never pruned, and neither is a release staged and not yet
installed.

On a production machine nothing else removes them, unless
`update.prune_releases` is set: then every update that succeeds ends with this
prune, as on a dev-mode machine. `doctor` says how many releases are past the
count.

| Flag | Meaning |
| --- | --- |
| `--keep` | Number of non-active releases to retain. `0` uses the manifest's policy. |

**A pruned release's images leave the runtime's image store with it**: the
digest references it pulled and the `<repo>:morzer-sha256-<hex>` names it
loaded from its bundle. A name stays when any release directory left on this
machine still names it, in this installation or any other, whatever that
release's role. `postgres@sha256:…` and `docker.io/library/postgres@sha256:…`
count as one name, and so do a bundled image's alias and the digest reference
it stands for. Images a release never declared, such as one hard-coded in a
Compose file, are never touched.

- **Removed means the name, not necessarily the bytes.** The image is deleted
  only when no other name and no container holds it, and a layer only when no
  other image shares it. A prune may free less disk than the images' sizes add
  up to.
- **Nothing is forced.** A name the runtime refuses because a container uses
  its image is reported as kept, with the reason, and the prune still exits 0.
  So does any other name it could not remove.
- **One unreadable directory stops all image removal.** If a release directory
  in any installation has a manifest that does not load, or a directory under
  `/etc` cannot be opened, the releases are pruned and no image is removed. The
  report names the directory; remove it if it is not a release. A fetch in
  progress meets this rule until it finishes.
- **Takes the deployment lock**, so it waits for or refuses beside an `update`
  of the same installation, as `update` does. `--wait` waits. `--dry-run` takes
  no lock and removes nothing.

```console
$ morzer release prune --keep 1 --dry-run
would remove 2 release(s): [1.4.0-dev.7.g3be286c 1.4.0-dev.6.g91aa0e2]
would remove 2 image(s):
  registry.example/erp/backend@sha256:4f1c…
  registry.example/erp/worker@sha256:0b9d…
```

With `--json`, `data` is:

```json
{
  "dry_run": true,
  "removed": ["1.4.0-dev.7.g3be286c", "1.4.0-dev.6.g91aa0e2"],
  "retained": 1,
  "images": {
    "removed": ["registry.example/erp/backend@sha256:4f1c…"],
    "kept": [{"ref": "registry.example/erp/worker@sha256:0b9d…", "why": "a container uses it"}],
    "skipped": ""
  }
}
```

`images.skipped` is why no image was removed at all, and empty when removal
ran. `dry_run` tells a plan from an act; `removed` reads the same in both.

Under [launchd](manifest.md#launchd) there is no shared image store. Once the
directories are gone, the installation's payloads that no release left in its
store names are removed, and so are the program copies no installed service
runs; a later `apply` copies one again from its release. `images.removed`
stays empty, and `images.skipped` says why nothing was collected: a directory
left in the store whose manifest will not load withholds it, as above, and so
does a service launchd still runs from a definition other than the one written,
as a restart that failed leaves it, or whose plist and record disagree, as an
apply cut short leaves them, until `morzer apply` puts it right. Every
prune that is not a dry run collects, even one that removes no release, so
running it again after fixing what `images.skipped` names finishes the job.

**Releases pruned by an older manager left their images behind, and those are
not reclaimed.** Their manifests went with their directories, so nothing says
which images were the manager's. To clear them by hand, list the product's
repositories with `docker image ls <repository>`, and remove with
`docker image rm`, never `-f`, only a name that no remaining release of **any**
installation uses. For each installation `morzer ls` shows,
`morzer --product <name> release list` lists its releases and
`morzer --product <name> release show <version>` the images each one names. A
bundled image is in the store as `<repo>:morzer-sha256-<hex>`, the digest with
its colon replaced.

## release trust

```sh
morzer release trust list
morzer release trust add <public-key>
morzer release trust remove <public-key>
```

`release trust list` shows the keys this installation accepts a release
signature from, and whether a signature is required at all. `init` sets both;
`add` and `remove` change the keys afterwards.

**Rotating a vendor key is three steps**, and while both keys are trusted a
release signed with either installs:

```sh
morzer release trust add RWQ...new
morzer update --to 1.5.0              # a release signed with the new key
morzer release trust remove RWQ...old
```

- **`release trust add` parses the key** with the parser verification uses, and refuses one
  that does not parse. `init` does the same for `--signing-key`. Adding a key
  that is already trusted changes nothing and says so, so a rotation script can
  be re-run.
- **A key is minisign's line, or names its suite**: `mldsa65:<base64>` or
  `mldsa87:<base64>` for a [post-quantum](#post-quantum-signatures) key, and
  `minisign-ed25519:<line>` for a minisign one, which is stored as the bare
  line so an older manager still reads it. Messages name an ML-DSA key by its
  suite and id.
- **`release trust remove` refuses the last minisign key while a signature is required**, because no
  release could be installed afterwards, and `update.auto_apply` needs a
  required signature. Trust the replacement first. Removing a key that is not
  trusted is an error naming the keys that are.
- A release already installed stays installed. One signed only with a removed
  key is refused from the next update, including one already staged.

`--dry-run` reports what would change, and the refusals above apply to it.

## release source

```sh
morzer release source list
morzer release source add https://<host>[:port] --bearer --secret <name>
morzer release source add https://<host>[:port] --basic --secret <name>
morzer release source remove https://<host>[:port]
```

The HTTPS servers this installation sends a credential to, and the secret each
credential is in, which `--secret` names. With `--bearer` the secret holds a token, sent as
`Authorization: Bearer …`; with `--basic` it holds `user:password`, split at the
first colon, so a password may contain colons. One trailing newline is not part
of the value. [Over HTTPS](#over-https) says which requests are sent it.

- **`add` takes a server and nothing more**: an `https://` URL with no path,
  query or password. A server is written as its authority, lower-cased and
  without `:443`, so two spellings of one server are one entry. Adding a server
  that has an entry replaces it and says what it replaced; adding the same entry
  again changes nothing. A secret that is not set yet is warned about, since the
  next fetch from that server would be refused for it.
- **`morzer release source remove` keeps the secret**, which `morzer secret remove` removes.
  Removing a server with no entry changes nothing and says so.
- `list` shows each server, its scheme and its secret's name, never a value.

Each change is journaled as a `config` operation naming the server, the scheme
and the secret, and `--dry-run` reports what would change and journals nothing.
`morzer doctor` warns when a configured server's secret is not set
(`release.source-credentials`). The entries travel in an export, and their
secrets with the other secrets, so a machine rebuilt with `installation import`
fetches its next update without a new token. A desired-state document does not
manage them.

An OCI registry is not configured here: it uses the Docker credentials, from
`docker login` and the credential helpers.

## What the loader enforces

Rules a bundle must satisfy before any of it runs:

- **Unknown manifest fields are an error.** A typo must not silently fall back
  to a default. Vendor keys live under `extensions.<namespace>`.
- **Images are pinned by digest.** A bare tag is rejected: an unpinned image
  makes a release mutable, and a mutable release makes rollback meaningless.
  A reference with a control or format character is rejected too: commands
  print it as written.
- **Paths are release-relative** and may not escape the root.
- **A declared-but-missing hook is a validation error**, and so is a hook
  without the executable bit. Both are knowable before the lock is taken.
- **Errors report line and column** from the source YAML.

See [Manifest](manifest.md) for the schema itself, and [Hook ABI](hooks.md) for
what the hooks are handed.
