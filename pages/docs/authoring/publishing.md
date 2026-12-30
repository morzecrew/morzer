---
title: Signing and publishing
icon: lucide/upload
summary: Building, signing and packing a bundle, and where to put it
---

# Signing and publishing

A bundle is a directory. Publishing it means summing it, signing it, packing it,
and putting it somewhere your users can reach.

Three commands, in this order:

```sh
morzer release build   ./my-product
minisign -Sm ./my-product/SHA256SUMS
morzer release archive ./my-product
```

If your release [carries its own images](bundled-images.md), `morzer release
pack ./my-product` comes first — it copies them out of your registry into the
bundle, and `build` then sums the result.

The order is forced rather than chosen. The signature is a file *inside* the
bundle — a sibling would not survive being packed and unpacked — so it has to
exist before the bundle is packed. The middle step is minisign's, or `morzer
release sign`'s when you [sign with a post-quantum key
too](#with-a-post-quantum-key-too).

## Build it

```sh
morzer release build ./my-product
```

Writes `SHA256SUMS` over every file in the bundle, then verifies the result the
same way `release verify` does, so a broken bundle fails on your machine rather
than on a customer's.

It writes **in place**: the bundle directory is modified. Your CI checks out
fresh so it never notices; running it in a working tree leaves a file to commit
or ignore.

A bundle that already carries a signature is refused, because regenerating the
list necessarily invalidates any signature over it. `--force` discards the
signature rather than building around it — keeping one that no longer verifies
produces exactly the artifact the chain exists to prevent.

## Sign it

The signature covers the `SHA256SUMS` that lists every other file. Two small
steps, each checkable by hand with standard tools, rather than one bespoke
signature only this program can verify.

```sh
minisign -Sm ./my-product/SHA256SUMS
```

That leaves both files **inside** the bundle:

```text
my-product/
├── SHA256SUMS
├── SHA256SUMS.minisig
└── …
```

Inside rather than beside, so the signature survives being packed into an
archive and unpacked again on the other machine.

### With a post-quantum key too

A minisign signature is Ed25519, which a large enough quantum computer could
forge. A bundle can carry ML-DSA signatures beside it, which a manager from
0.24 checks against the ML-DSA keys its operator trusts. `release sign` makes
them, after `release build` and before `release archive`:

```sh
morzer release key generate ./release.mldsa65.key   # once; prints the public key
morzer release build   ./my-product
morzer release sign    ./my-product --key ./release.mldsa65.key --key ./morzer-bundles.key
morzer release archive ./my-product
```

`release key generate` writes a new ML-DSA-65 key, readable only by you, and
prints its public half as one line beginning `mldsa65:`. Publish that line
beside your minisign key; your users trust it with `release trust add`, as they
trust the minisign one. From then on, sign every release with it: an
installation that requires a signature and trusts the key refuses a release
without one.

`release sign` writes `PQSUMS`, a second checksum list, and `PQSUMS.sigs`, the
ML-DSA signatures over it, then writes `SHA256SUMS` again so it lists both, and
signs that with minisign when you give it the minisign key. A manager before
0.24 checksums the two new files like any other and checks the minisign
signature as it always has. `--key` is given once per key, and the command
tells the kinds apart by each file's first line. The minisign key must have no
password; if yours has one, leave it out, and sign `SHA256SUMS` by hand
afterwards with `minisign -Sm`. A bundle already carrying a
`SHA256SUMS.minisig` is refused without the minisign key, since the new list
would leave that signature over the old one.

It signs only a bundle whose `SHA256SUMS` still matches its files, so run it on
the tree `release build` just built. It verifies what it wrote against the
keys' public halves, and a bundle that fails is put back as it was. A
`release build` after it refuses the signed bundle until you pass `--force`,
which removes `PQSUMS` and both signatures, as it does for minisign's.

The list has to be complete. A bundle that ships a `SHA256SUMS` naming only some
of its files is refused, naming the ones it left out — an unlisted file is a
file the signature does not cover, and the file an attacker adds is a file
nobody listed. `release build` produces a complete list by construction.

## Pack it

```sh
morzer release archive ./my-product
# wrote demo-1.3.0.tar.zst
```

`tar.zst` is the format the manager reads. A bundle and its archive produce the
**same content digest**, so a digest you record from the directory verifies the
archive and vice versa — publishing does not change what a release *is*.

Pack a release that runs on Linux or a Mac on one of them. Windows keeps no
executable bit, so an archive written there records none, and the hosts refuse
its hooks and `release:` programs. `release archive` warns about it.

Two archives of the same tree are byte-identical, and `SOURCE_DATE_EPOCH` is
honoured. See [entry order and reproducibility](../reference/release-commands.md#release-archive)
for what that costs and what it buys.

### If you roll your own `tar`

Supported, and sometimes necessary — a pipeline that cannot run morzer still
has to produce a bundle. Two rules it must keep, both of which the commands
above keep for you:

```sh
cd ./my-product
find . -type f ! -name SHA256SUMS ! -name SHA256SUMS.minisig \
    -exec sha256sum {} + | sed 's| \./| |' > SHA256SUMS
minisign -Sm SHA256SUMS

{ echo manifest.yaml
  find . -type f ! -path ./manifest.yaml | sed 's|^\./||' | LC_ALL=C sort
} > ../entries.txt
tar --zstd -cf ../demo-1.3.0.tar.zst --no-recursion -T ../entries.txt
```

**`manifest.yaml` must be the first entry.** The extraction budget is read from
the manifest before anything large is extracted, which only works while it
arrives first — so an archive that begins with anything else is **refused**,
whatever it contains. `tar -C ./my-product .` emits entries in directory order,
which no `tar` implementation specifies, and is the usual way to get this
wrong.

**The checksum list must be complete.** If your pipeline writes one by hand,
verify it with `sha256sum -c SHA256SUMS` *and* by comparing its line count
against the same file set the list covers:

```sh
find . -type f ! -name SHA256SUMS ! -name SHA256SUMS.minisig | wc -l
wc -l < SHA256SUMS
```

Nothing but regular files and directories, either way. Symlinks, hardlinks and
device nodes are refused at extraction, so an archive containing one will not
install.

### The key

```sh
minisign -G -p morzer-bundles.pub -s morzer-bundles.key
```

With minisign 2, add `-E`: `minisign -G -E` makes an Ed25519 key. Without it
minisign 2 makes an SLH-DSA key, which morzer refuses.

The private half belongs in your release pipeline and nowhere else.
`release sign` and `release index` sign with it on the machine they run on, so
run them there and never on a deployment host, which is the one machine the key
should never be on.

Ship the public half in the bundle as `minisign.pub`, the file `minisign -G`
wrote, and copy it in before `release build`, so `SHA256SUMS` lists it and the
signature covers it:

```sh
cp morzer-bundles.pub ./my-product/minisign.pub
```

A bundle that ships its key declares that it is signed. `release verify`,
`release archive` and `release push` refuse one whose signature does not verify
against the key it ships, and one that ships a key with no signature. `release
build` runs before you sign, so it accepts both.

An `init` given no key trusts the one your bundle ships, prints it, and requires
every later release to be signed by it. That pins your users' installations
from the first install on; it does not verify the first install.

So the copy in the bundle does not replace publishing the key. A key checked
against the signature it came with proves only that the two agree, not who made
them. Publish the public half where your users will look for it, so they can
compare it with what `init` printed. A user who wants the first install checked
too hands it to `init`, and one with an installation that trusts no key adds it:

```sh
# At creation, with the rest of their init flags:
morzer init … --signing-key RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3

# Or on an installation that already exists:
morzer release trust add RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3
```

A trusted key, given or shipped, means a signature is required, unless the user
passed `--require-signature=false` to `init`. To rotate your key, have users
trust the new one, ship a release signed with it, then have them run `morzer
release trust remove <old-public-key>`. Replace `minisign.pub` in that same
release: a bundle signed by the new key that still ships the old one is refused.
Skip the procedure and every installation refuses the release, naming the new
key's id, until its operator trusts the key you publish.

!!! warning "Say what a signature means, and what it does not"

    It proves a bundle came from the holder of your key. It does not prove the
    bundle is safe to run — hooks execute as root on your users' machines either
    way. Signing narrows *who* can hand them a release; it does not narrow what
    a release can do. Do not let your documentation imply otherwise.

## Check it before you ship it

```sh
morzer release verify ./my-product --signing-key RWQf6LR…
```

Validates the manifest, checks every referenced file exists, verifies the
`SHA256SUMS` against the contents, and checks the signature. A shipped
`minisign.pub` must be the given key that signed, which catches a stale one.
Without `--signing-key`, `verify` still checks the signature against the key the
bundle ships, and says that this proves only that the two agree. It needs no
installation on the machine, so it belongs in your CI as a required check.

```yaml title=".github/workflows/release.yaml"
- run: morzer release verify ./bundle --signing-key ${{ vars.SIGNING_KEY }}
```

## Publish it

| Where | Reference your users pass |
| --- | --- |
| Any HTTPS host | `https://releases.example/demo-1.3.0.tar.zst` |
| An OCI registry | `oci://registry.example/demo/bundle:1.3.0` |
| A file they copy | `./demo-1.3.0.tar.zst` |

**HTTPS** is a static file on any web server. TLS is not optional on the client
side and a redirect out of it is refused, so a plain-HTTP mirror will not work.
A server that serves bundles only to customers who log in works too: a customer
stores the token or login you give them as a secret and names your server with
`morzer release source add`, and `morzer init --source-secret-file` takes it for
the first install. It is sent only to that server, so a redirect to a CDN on
another host carries nothing.

**An OCI registry** is the remote transport that lets `morzer update --check`
find your newer versions, and the only one an installation can follow as a
channel, because a registry keeps a tag list and a URL does not. Publish the
archive with `release push`:

```sh
morzer release push demo-1.3.0.tar.zst oci://registry.example/demo/bundle
```

It checks the archive the way `release verify` checks a bundle — add
`--signing-key` to check the signature too — and takes the version from the
manifest. A version already published with different content is refused; with
the same content it is reported as already published and the command succeeds,
so a step that failed further on can simply run again. It prints two digests,
each labelled with its use: the manifest digest pins `oci://…@sha256:`, and the
content digest is the one to [give your users](#tell-them-the-digest).

The check and the push are separate requests, and a registry has no
conditional tag write, so two pipelines pushing the same version at the same
moment can both pass the check. Publish to a repository from one pipeline at a
time — in GitHub Actions, a `concurrency` group per repository.

`oras` publishes the same artifact by hand, without any of those checks:

```sh
oras push registry.example/demo/bundle:1.3.0 \
    --artifact-type application/vnd.morzer.release.bundle.v1 \
    demo-1.3.0.tar.zst:application/vnd.morzer.release.bundle.v1.tar+zstd
```

`oras push` overwrites a tag without a word, so look before you push.

Credentials come from the ambient Docker configuration, on your build machine
and on your users' machines alike, so anyone who has run `docker login` for the
registry your *images* come from can already fetch the bundle that pins them.

Either remote transport takes at most 512 MiB, compressed. A bundle larger than
that, usually one [carrying its own images](bundled-images.md#size), is handed
over as a file.

### Moving a channel

A channel is a tag that moves, such as `stable` or `main`, and installations
that set `update.channel` to it follow wherever it points. `--channel` moves it
once the version is in place:

```sh
morzer release push demo-1.3.0.tar.zst oci://registry.example/demo/bundle --channel stable
```

The channel moves only after the version tag resolves to what was just pushed,
so machines are never pointed at a half-published release. If a channel move
fails, the version is already there: run the same command again, and it reports
the version as already published and moves the channel. A channel can't be
named like a version — `update --check` would offer it as one.

By hand, push the version first, then point the channel at it:

```sh
oras push registry.example/demo/bundle:1.3.0 \
    --artifact-type application/vnd.morzer.release.bundle.v1 \
    demo-1.3.0.tar.zst:application/vnd.morzer.release.bundle.v1.tar+zstd
oras tag registry.example/demo/bundle:1.3.0 stable
```

**A machine only follows a channel forward.** The tag can be moved back, but a
machine following it refuses to stage a version older than the one it runs, and
records the refusal. Moving
`stable` back to `1.2.0` after a bad `1.3.0` therefore changes nothing on a
machine that already took `1.3.0`. Publish `1.3.1` with the fix and move the tag
to it; an operator who needs the old release now runs `morzer rollback`.
`release push` warns when it moves a channel backwards, and moves it anyway.

### Keeping the images it pins

Your release pins each image by digest, and a digest is not a tag. A registry
whose retention deletes untagged images can delete one a published release
still pins, and nobody notices until a customer installs it. `--tag-images`
tags every image under the prefix you name before the version is written:

```sh
morzer release push demo-1.3.0.tar.zst oci://registry.example/demo/bundle \
    --tag-images registry.example/demo
```

Each image under the prefix gets a tag such as `morzer-demo-1.3.0-5f1c0e9a2b7d`
in its own repository, so the push needs write access there too. Third-party
images outside the prefix, and images [carried in the
bundle](bundled-images.md), are left alone. Images on Docker Hub can't be
tagged this way.

If an image can't be tagged, the version is not written and no channel moves.
That includes an image the registry has already deleted, which no customer
could pull. Fix it and run the same command again. The
[reference](../reference/release-commands.md#tagging-the-images-it-pins) has
the details.

### Signing the channel's index

A channel that stops moving looks the same to a machine whether you released
nothing or someone who controls the registry froze it on an old release with a
known hole. A signed index tells the two apart. It names the release the
channel points at and a date it expires, and you re-sign it before that date
whether or not you released. A machine that follows the channel and pins your
key warns once the index expires, and refuses a bundle the index does not name.
What the machine checks is in
[updating](../operating/updating.md#a-channel-that-stops-moving).

```sh
morzer release index oci://registry.example/demo/bundle:stable --key ./release.key
```

It pulls the bundle `stable` points at and writes its version and content
digest, a sequence, which is the time in milliseconds, and an expiry seven days
out. It signs that with the key and pushes it beside the channel as
`stable.index`. `--valid-for 72h` sets another expiry, and `--dry-run` signs and
pushes nothing. The [reference](../reference/release-commands.md#release-index)
has the document and what the command refuses.

Run it after every channel move, and on a schedule shorter than the expiry. The
key is the one your bundles are signed with, since a machine checks the index
against the keys it already pins for your releases. It has to have no password,
because a scheduled job has nobody to type one. If you keep a password on it,
sign by hand, as shown below.

Give `--key` again with your ML-DSA key, and the index carries
`index.json.sigs` too, which a machine from 0.24 checks against the ML-DSA keys
it trusts for your releases:

```sh
morzer release index oci://registry.example/demo/bundle:stable \
    --key ./release.key --key ./release.mldsa65.key
```

The expiry is a trade. A short one notices a freeze sooner, and costs a job that
must not miss. A re-sign that does not happen makes every machine following the
channel warn, and refuse to install unattended under `auto_apply`, until you
re-sign. Seven days with a daily job leaves six days to notice the job failed.
Taking the index away does not switch the check off: a machine that accepted
one keeps judging the channel by it until it expires.

The sequence check and the push are separate requests, like `release push`'s,
so run every `release index` and `release push` of a repository in the same
concurrency group. Two runs that overlap anyway can leave the older index on the
tag. A machine that took the newer one refuses it as a replay, and the next
re-sign puts a higher sequence there.

By hand, write the document, sign it, and push both files under the index tag.
The digest is the content digest `release push` printed for the release the
channel points at:

```sh
cat > index.json <<EOF
{"schema": 1, "channel": "stable", "sequence": $(date -u +%s)000,
 "issued_at": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
 "expires_at": "$(date -u -d '+7 days' +%Y-%m-%dT%H:%M:%SZ)",
 "release": {"version": "1.3.0", "digest": "sha256:bcca96e8…"}}
EOF
minisign -Sm index.json
oras push registry.example/demo/bundle:stable.index \
    --artifact-type application/vnd.morzer.channel.index.v1 \
    index.json:application/vnd.morzer.channel.index.v1+json \
    index.json.minisig:application/vnd.morzer.channel.index.v1.minisig
```

`date -d` is GNU's. On macOS, write the expiry as
`$(date -u -v+7d +%Y-%m-%dT%H:%M:%SZ)`. Each re-sign needs a sequence higher
than the last one, which the time gives you as long as the clock does not go
back.

## Tell them the digest

```sh
morzer release verify ./my-product | tail -1
# sha256:bcca96e8020143562b3040e9c443f36ae57d8e2594c59b7f2499902416b211c5
```

Put it in your release notes. It is what turns

```sh
morzer update https://releases.example/demo-1.3.0.tar.zst
```

into

```sh
morzer update https://releases.example/demo-1.3.0.tar.zst --digest sha256:bcca96e8…
```

— the difference between "a release claiming to be 1.3.0" and "the release you
published as 1.3.0".

## Versioning

The version in your manifest is semantic and the manager compares it as such.

### Never republish a version with different content

The manager refuses a version already installed with a different digest, rather
than overwriting it. There is no `--force`. The refusal is deliberate: the
release store is keyed by the version string and `current` and `previous` are
symlinks into it, so overwriting a directory would silently change what
`rollback` returns to.

**What to do instead is publish a prerelease.** Every build that is not a
release gets its own version, so nothing ever collides:

```sh
morzer release build ./my-product --version-from-git
# 1.4.1-dev.7.g3be286c
```

`--version-from-git` finds the last commit that changed the bundle directory,
counts how many commits it holds past the nearest tag, and renders that as
`<next-patch>-dev.<distance>.g<sha>`. In a repository that holds more than the
bundle, a commit to anything else leaves the version alone. A commit that changes
the bundle always moves it, even one that restores earlier content. Three
properties, each load-bearing:

- **The patch is bumped.** `1.4.0-dev.7` sorts *below* `1.4.0`, so a development
  build named after the tag it follows would sort behind the release it comes
  after. Guessing the next patch is what makes it sort forward.
- **The sha is in there.** Commit distance is not unique across branches: two
  branches seven commits past `v1.4.0` both produce `dev.7` with different
  content, which is exactly the collision the never-republish rule catches.
- **The sha is a prerelease identifier, never build metadata.** OCI tag grammar
  excludes `+`, so a version carrying metadata could never be a registry tag —
  and `metadata.version` refuses one anyway, because build metadata is kept in
  the store's directory name and ignored by every comparison. Two builds
  differing only in metadata would be distinct releases that nothing can tell
  apart. Constraints such as `upgrade_from: ">=1.0.0+build.7"` are unaffected:
  a range is not an identity.

When the tag already holds the bundle as it is — a build on the tag, or past it
with only other files changed — and the bundle directory is clean, the version
is the tag verbatim: `1.4.0`, no suffix. That is the release build, and the
only shape that produces a non-prerelease version.

Uncommitted changes in the bundle directory are refused; changes elsewhere in
the repository are not the bundle's. `--allow-dirty` stamps
`1.4.1-dev.7.g3be286c.dirty`, which sorts after the clean build at the same
commit — the correct reading, since it has content the commit does not. A
pipeline that writes into the bundle before building, such as pinning image
digests into `manifest.yaml`, leaves it dirty: commit that change before you
tag, or pass `--version`. `--allow-dirty` never produces a release version.

!!! warning "Shallow checkouts fetch no tags"

    `actions/checkout` defaults to `fetch-depth: 1` and fetches no tags, so
    `git describe` fails. morzer **fails loudly** rather than defaulting to
    something plausible: a silent `0.0.0` would produce a bundle that installs,
    collides, and confuses. Set `fetch-depth: 0`, or pass `--version`.

`--version` is the real interface and accepts any valid semver, so calendar
versioning or a CI build number works — `--version-from-git` is the sugar on
top of it.

With neither flag, `build` uses the manifest's own version and stamps nothing.
The one version it refuses there is `0.0.0`, the placeholder a scaffolded
bundle carries: it is legal at every other gate, so a forgotten flag in CI
ships a bundle that is clean everywhere and collides with the *next* forgetful
build.

### Say what a release can and cannot do

**Bump `database_schema_max` when a release can read a newer schema**, and set
`rollback_safe: false` when its migrations are one-way. These are what let the
manager refuse an unsafe rollback instead of corrupting a database quietly.

**A release without `database_schema_max` reads no known schema**, unless it
declares `database: none`. Releases from before you declared schema fields
declare none, so the first update that
declares `database_schema_produces` over one is not installed unattended, and
rolling back to one needs a restore. Ship a release that declares
`database_schema_max` before the one that first declares
`database_schema_produces`: an update from it can then install unattended, as
long as the schema produced is within that max.

`rollback_safe: true` now decides more than it used to, and this is the most
important thing on this page to re-read. It has always gated `rollback`. It also
decides whether a release may install itself on a customer's machine with nobody
present — so declaring it carelessly no longer costs a refused rollback, it
costs an unattended update that ends somewhere the previous release cannot read.

Unattended installs are opt-in from **both** sides, and yours is
`database_schema_produces`:

```yaml
compatibility:
  rollback_safe: true
  database_schema_min: 12
  database_schema_max: 14
  database_schema_produces: 14   # what my migrations leave the database at
```

Declaring it says what your migrations do, which is what lets the manager run
the rollback assessment *before* installing rather than after. Omitting it is a
valid and conservative choice: your releases are still fetched, verified and
staged on your customers' machines, and they are still told one is waiting —
they just install it themselves. See
[unattended updates](../operating/unattended-updates.md).
