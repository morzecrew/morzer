# RFC 0031 — Images of pruned releases

- **Status:** 🚧 In progress — written 2026-10-15. **P1 (the spike) done
  2026-10-19** (§2.2). Its finding, that §4.1's string subtraction does not
  keep the names decision 3 excludes, is answered by decision 14. **P2 built
  2026-10-20**: `release prune` and dev mode's prune remove the images only
  the pruned releases named. What remains is demand-gated (§9). Of the build's
  two proposals in
  [logs/prune-release-images.md](../logs/prune-release-images.md), decision 15
  records the first: a name already absent counts as removed rather than kept
  (§4.5, decision 8). The second, that 0023 §6's count of optional
  capabilities is now 9, was overtaken by 0023 P3's own baseline, which its
  reconciliation records (the log says why, 2026-11-23). Ruled 2026-10-16:
  decisions 1, 3, 4, 5 and 9 as written, 11 and 12 settled, 13 added. Ruled
  2026-10-19: 14 added, 4 and 11 stand. Decisions 16 and 17 record what
  #735 changed for #718, from [logs/issue-718.md](../logs/issue-718.md),
  accepted by the author in #740.
- **Scope:** What happens to container images when a release is pruned. Today
  the release directory goes, including the image layout a bundle carried, and
  every image the runtime pulled or ingested for that release stays in its
  store for the life of the machine. This RFC removes those images when the
  release that needed them is pruned, and only when no release of *any*
  installation on the machine still names them. Covers the candidate set, the
  machine-wide exclusion, what the runtime port gains, the order of removal,
  failure semantics and what `release prune` reports. Deliberately not a
  general image garbage collector, not `docker image prune`, not automatic
  pruning on a production machine, and not deduplication of layers across
  releases ([0011](0011-bundled-container-images.md) §8 keeps that apart).
  One optional runtime capability; no manifest change; no installation schema
  change.
- **Related:** [`internal/lifecycle/ops/prune.go`](../internal/lifecycle/ops/prune.go)
  (`PruneReleases`, `InstalledReleases`),
  [`internal/lifecycle/ops/update.go`](../internal/lifecycle/ops/update.go)
  (`stepPruneReleases`, dev mode only),
  [`internal/cli/release.go`](../internal/cli/release.go) (`release prune`),
  [`internal/domain/image.go`](../internal/domain/image.go)
  (`RuntimeImageRefs`, `LocalAlias`),
  [`internal/ports/runtime.go`](../internal/ports/runtime.go) (`ImageInspector`,
  `ImageIngester`), [`internal/lifecycle/ops/list.go`](../internal/lifecycle/ops/list.go)
  (`DiscoverProducts`, `forInstallation`),
  [`tools/runtimecheck`](../tools/runtimecheck),
  [0011](0011-bundled-container-images.md) (§8 deferred this; decision 20),
  [0020](0020-several-installations-on-one-machine.md) (installations share a
  daemon), [0023](0023-runtimes-beyond-compose.md) (decision 7 and the §6
  port budget), [0001](0001-update-and-rollback.md) (`rollback --to`)
- **Origin:** Item 5 of the requests filed while packaging `erp-standalone` as a
  bundle, 2026-10-15. A dev VM following the rolling `main` channel pulls a new
  backend image, about 50 MB, on every update; dev mode prunes releases after
  every update and nothing removes their images, so the disk fills fastest on
  exactly the machine meant to be disposable.

---

## 1. Problem

Retention reclaims a release directory and leaves its images. On a production
machine that is slow, because releases are pruned only when an operator runs
`release prune`. On a dev machine following a channel it is the steady state:
every update pulls new digests, every update prunes, and the image store grows
by one release's private images per update until the disk is full. No command
the manager offers gets those bytes back. `docker image prune` does, and also
removes whatever else on the host it judges unused, which is not the
manager's to decide.

[0011](0011-bundled-container-images.md) §8 saw this coming and deferred it:
*"Garbage collection of ingested images. Images loaded for a release that was
later rolled back stay in the local store. Existing `docker` pruning applies; a
manager-owned lifecycle is a separate design."* This is that design, scoped to
the narrowest lifecycle that answers the complaint: an image goes when the
release that needed it goes, and not otherwise.

## 2. Current state

Verified against `bd74239`.

- **Pruning removes the directory and nothing else.** `PruneReleases`
  (prune.go:112-150) calls `atomicfs.RemoveAll(e.Root)` on each release beyond
  retention. Current, previous and staged releases are exempt (`Exempt`,
  prune.go:39), and the count is over non-exempt releases only. The directory
  holds the bundle's own image layout, `images/` (`release.ImagesDirName`,
  internal/release/imagelayout.go:23), so a bundled image's *layout* is already
  reclaimed. What is never reclaimed is the copy in the runtime's store.
- **What the store holds for a release** is exactly `Manifest.RuntimeImageRefs`
  (image.go:320-327): the manifest's digest-pinned reference for a pulled image,
  and for a bundled one the alias `<repo>:morzer-sha256-<hex>`
  (`ImageSpec.LocalAlias`, image.go:150-158), derived from the digest and so
  identical in every installation that bundles the same image. The only image
  removal in the codebase is the best-effort untag of ingest's loopback name
  (internal/adapters/runtime/compose/ingest.go:146-154).
- **Dev mode prunes after every update; production never does.** update.go:407-416
  appends `stepPruneReleases` only `if inst.IsDev()`, and says why: on a
  production host, retention is the operator's decision about disk they own.
  The step is `OnFailure: engine.Continue` (update.go:825-831).
- **`release prune --dry-run` exists** — `--dry-run` is the global flag,
  passed into `PruneReleases` (internal/cli/release.go:423) — but its JSON is
  `{"removed": …, "retained": …}` (release.go:428-430) with **no marker that it
  was a dry run**: a script reading `removed` cannot tell a plan from an act.
- **Prune takes no lock and journals nothing** (prune.go has no `withLock`).
- **Installations share one image store.** [0020](0020-several-installations-on-one-machine.md)
  says so twice (:31-33, and the non-goal at :156: *"They share a Docker
  daemon, a port space, a `/run` tmpfs and a disk"*). Two installations of one
  product, or two products built on a common base, reference the same digests,
  and a bundled alias is the same string in both. The runtime port answers
  `Status` for one project at a time (`ServiceState.Image`, ports/runtime.go:325),
  so nothing in the port can see another installation's containers, let alone
  workloads the manager did not start.
- **The machine can be enumerated.** `DiscoverProducts` (list.go:334) reads
  `<root>/etc/*/installation.yaml` and returns `Products` and `Undecidable` —
  directories this process could not open — and `forInstallation` (list.go:273)
  scopes a read-only `Deps` to another product. `ls` is built from both.
- **A retained release is a rollback target**, through `rollback --to` and
  `update --to`, and [0011](0011-bundled-container-images.md) decision 20
  makes a missing bundled image a refusal, never a pull. Removing a retained
  release's images would turn an offline rollback into a refusal; removing a
  pruned release's images costs nothing, because without its directory the
  manager cannot install that release at all.
- **The runtime port has no image listing or removal.** Image capabilities are
  optional and type-asserted: `ImageInspector.HasImage` (ports/runtime.go:423)
  and `ImageIngester` (:529). [0023](0023-runtimes-beyond-compose.md) decision 7
  (`LOCKED`): *"The port may grow methods; it may not grow `switch kind`"*, and
  `tools/runtimecheck` fails the build on `compose`, `docker`, `podman` or
  `quadlet` above `internal/adapters` (check.go:31). §6 of 0023 counts the
  whole port surface — 13 core methods and 8 optional capabilities — as the
  baseline the Quadlet adapter is measured against.

### 2.1 Measured: the daemon guards the last name, not the image

Docker 29.7.2, 2026-10-15, with a throwaway image built `FROM scratch`, tagged
twice, and a *stopped* container created from the first tag:

```text
$ docker image rm probe:a            # one of two names; a container uses the image
Untagged: probe:a                    # exit 0
$ docker image rm probe:b            # the last name
Error response from daemon: conflict: unable to remove repository reference
"probe:b" (must force) - container 24a6912ae17c is using its referenced image
76d69844b895                         # exit 1
$ docker image rm <id>
Error response from daemon: conflict: unable to delete 76d69844b895 (must be
forced) - image is being used by stopped container 24a6912ae17c   # exit 1
```

So an unforced removal will never delete bytes a container still needs — and
will **happily remove a name** while another name keeps the bytes. That is the
case that matters here: another installation's retained release resolves its
images *by name*, and a removed alias is a refused rollback there
(0011 decision 20) whatever the daemon kept. The daemon's refusal is a guard
for containers. It is not a guard for other installations, and the design may
not lean on it as one (decision 4).

What `docker image rm repo@sha256:…` does to an image the daemon recorded as
a digest reference after a pull, which is how every non-bundled image of a
release is named, P1 measured: §2.2. It also refines the rule above: the
daemon guards the last repository on an image, not the last name.

### 2.2 Measured in P1: digest references, aliases, the refusal, the window

Docker Engine 29.7.2 (API 1.55), Compose 5.5.1, 2026-10-19, on the **classic
image store**: `docker info` reports storage driver `overlay2` and no
`driver-type io.containerd.snapshotter.v1`. A fresh Engine 29 install uses the
containerd image store, which removes images by separate code; nothing here
was measured on it. Each image is busybox plus its own label or layer, so it
has its own ID, pushed to a throwaway `registry:2` on `localhost:34781`, its local
names removed, and pulled back by digest. Below, `R` is
`localhost:34781/rfc31p1/<repo>`, `D` its digest, and `A` the alias
`R:morzer-sha256-<hex of D>`; output is otherwise verbatim, with IDs
shortened.

**A pulled image** carries one name and no tag:

```text
$ docker pull -q R@D
$ docker image inspect --format '{{json .RepoTags}} {{json .RepoDigests}}' <id>
[] ["R@D"]
$ docker image rm R@D                   # no container
Untagged: R@D
Deleted: sha256:8f7fca60498b…           # exit 0, image gone
$ docker image rm R@D                   # again
Error response from daemon: No such image: R@D             # exit 1
```

A manifest may pin `R:t@D`; the pinning rule permits a tag beside the digest.
`docker pull R:t@D` records `R@D` and no tag `t`, and `docker image rm R:t@D`
prints `Untagged: R:t@D` and removes `R@D` (exit 0).

**A bundled image.** What `ingestOne` runs, with the registry standing in for
the loopback server — `docker pull 127.0.0.1:34781/rfc31p1/bundled@D`,
`docker tag` of that to `A`, `docker image rm` of the loopback name — leaves
one tag and no digest reference. The manifest's own reference does not
resolve, as decision 19 of 0011 says:

```text
$ docker image inspect --format '{{json .RepoTags}} {{json .RepoDigests}}' <id>
["A"] []
$ docker image inspect R@D
Error response from daemon: No such image: R@D             # exit 1
$ docker image rm A                     # no container
Untagged: A
Deleted: sha256:d768a207a486…           # exit 0, image gone
```

**The in-use refusal**, which `ErrImageInUse` is classified from. A container
created from the name; the text is the same stopped and running, and the same
for `A`:

```text
$ docker image rm R@D
Error response from daemon: conflict: unable to remove repository reference "R@D" (must force) - container 5044c9c7c33e is using its referenced image 8f7fca60498b
                                        # exit 1
$ curl --unix-socket /var/run/docker.sock -X DELETE http://localhost/v1.55/images/R@D
{"message":"conflict: unable to remove repository reference \"R@D\" (must force) - container 352df8c5e9b9 is using its referenced image 8f7fca60498b"}
                                        # HTTP 409
```

An absent reference is `No such image: R@D`: also exit 1, HTTP 404. The exit
status does not tell the two apart, so the adapter reads stderr and keys on
`conflict: unable to remove repository reference`. By image ID the text
differs (`unable to delete 8f7fca60498b (must be forced) - image is being used
by stopped container …`, and `(cannot be forced) … running container …`), and
the design never removes by ID.

**The refusal guards the last repository, not the last name.** The daemon
counts one repository's names — at most one tag, and any digest references —
as a single reference. With a container running:

| Names on the image | `docker image rm` of | Result |
| --- | --- | --- |
| `R@D`, `R:t` | `R@D` | conflict, exit 1 |
| `R@D`, `R:t` | `R:t` | conflict, exit 1 |
| `R@D`, `other:t` | `R@D` | `Untagged: R@D`, exit 0 |
| `R@D`, `A`, `third:t` | `A` | `Untagged: A`, `Untagged: R@D`, exit 0 |

§2.1's two names were two tags of one repository, which count as two.

**Removing a tag removes that repository's digest references with it**, in the
same call, when no other tag of the repository stays on the image. No
container; the image is bundled by one release (`A`) and pulled by another
(`R@D`):

```text
$ docker image inspect --format '{{json .RepoTags}} {{json .RepoDigests}}' <id>
["A"] ["R@D"]
$ docker image rm A
Untagged: A
Untagged: R@D
Deleted: sha256:14cb573321c1…           # exit 0
```

The same whichever came first, the ingest or the pull. Removing `R@D` instead
prints only `Untagged: R@D` and leaves `A` (exit 0).

**The daemon normalizes names.** `busybox@sha256:fd7dc986…` and
`docker.io/library/busybox@sha256:fd7dc986…` inspect to the same ID;
`docker image rm docker.io/library/rfc31p1-norm:a` printed
`Untagged: rfc31p1-norm:a`; and `R:t@D` above is the name `R@D`.

**Finding: §4.1 as first written did not keep the names decision 3 excludes.
Under §9 this halted P2.** `remove = candidates − referenced` subtracted
strings. A pruned
release's alias `A` is not the string `R@D` a remaining release pulls by, so
`A` is in `remove`, and removing `A` removes `R@D`. That happens wherever one
image, from one repository and pinned by one digest, is bundled by a pruned
release and pulled by a remaining one: one product installed from a bundle in
one installation and from its registry in another, a vendor that stopped
bundling an image between two releases, two products sharing a base pinned by
the same digest. The daemon refuses only while a container uses the image and
every name on it is in `R`; with a name in another repository the digest
reference goes while the container runs (the table's last row). Spelling does
the same with no alias: manifests that pin `postgres:17@D` and
`docker.io/library/postgres@D` are two references to §4.1 and one name to the
daemon, so pruning one release removes the name the other resolves by.
Decision 4 stands; this is one more way the refusal is no guard for
references. Closed by subtracting normalized references, an alias
`R:morzer-sha256-<hex>` counting as `R@sha256:<hex>`: decision 14, ruled
2026-10-19, and §4.1.

**Bytes.** Removing the last name deleted a layer only when nothing else held
it. A 50 MB layer made by `docker build` stayed after `Deleted: <image id>`,
because BuildKit's cache held it; a 50 MB layer made by `docker commit` went,
and `rm` printed `Deleted:` twice, image then layer. §6's wording and decision
12 stand.

**The §7 window**, from the prune listing release directories to
`docker image rm` returning, timing what §4.4 does in its order: list two
installations' nine release directories, read each 5 KB manifest (read, not
parsed), `RemoveAll` the pruned one, remove one reference. Times include
starting the `docker` CLI, as the adapter does; listing and reading took 0.2 ms
or less. 30 runs per case, milliseconds, on a daemon other jobs share:

| Case | `RemoveAll` p50 | `rm` p50 | Window min / p50 / p90 / max |
| --- | --- | --- | --- |
| `R@D`, image and its 50 MB layer deleted | 0.0 | 18.5 | 16.5 / 18.6 / 22.7 / 23.9 |
| `A`, same image, and a 50 MB `images/` layout | 2.9 | 18.4 | 19.3 / 21.3 / 39.3 / 57.9 |
| `R@D` untagged, bytes kept by `A` | 0.0 | 9.8 | 8.7 / 9.9 / 11.2 / 14.4 |

Each further reference in one prune adds an `rm`, 10–19 ms p50, to the window
of every reference after it. The other installation has to fit into it its
`.staging-*` directory appearing, the fetch, the rename, and its first look at
the image: `docker image inspect`, 9.0 ms p50 (n=30). For an alias that look
is `ingest-images`, the step after staging. For a pulled reference it is
`pull-images`, after `validate-runtime`, whose `docker compose config` alone
took 63.2 ms min and 81.7 ms p50 (n=30) — longer than any one-reference
window above. The fetch and the engine's own work between steps were not
timed. Decision 11 makes a real window the condition for reopening it; this
one is not zero, it is a few tens of milliseconds per prune, and whether that
is real in the row's sense is the author's ruling.

## 3. Goals / Non-goals

**Goals**

- A pruned release's images leave the store with it, on both pruning paths:
  `release prune` and dev mode's automatic prune.
- No image a release of *any* installation on the machine still names is
  removed, and no image a container uses is deleted.
- An operator can see beforehand what would go (`--dry-run`) and afterwards
  what went and what was kept, with why.

**Non-goals**

- **A general garbage collector.** Images the manager did not put in the store
  for a release it is pruning are not its to judge — another product's,
  the busybox volume helper's, an operator's own. `docker image prune` exists
  for the host's owner.
- **Automatic pruning on a production machine.** update.go:407-413 is a
  deliberate asymmetry and this RFC keeps it: production images go only when an
  operator prunes.
- **Images named only in Compose files.** A vendor may hard-code an image the
  manifest never declares. It is not in `RuntimeImageRefs`, the manager never
  pulled it by that identity, and it is not a candidate.
- **Layer deduplication** ([0011](0011-bundled-container-images.md) §8, a
  different and larger design).

## 4. Design

### 4.1 The candidate set and the exclusion set

```text
candidates = ⋃ RuntimeImageRefs(r)   for r in the releases this prune removes
referenced = ⋃ RuntimeImageRefs(r)   for every release directory that remains,
                                     in every installation DiscoverProducts finds
remove     = { c in candidates : key(c) ∉ { key(r) : r in referenced } }
```

`key` is the name the daemon resolves, not the string a manifest spells
(§2.2, decision 14): the normalized repository — `postgres`,
`docker.io/library/postgres` and `index.docker.io/library/postgres` are one —
with the digest, and an alias `R:morzer-sha256-<hex>` keyed as
`R@sha256:<hex>`. Removing an alias also removes its repository's digest
reference on the same image, so an alias may go only when no remaining
release names that repository and digest by either spelling. A reference no
key can be computed for is kept, for the reason §4.2 keeps everything when the
machine cannot be read.

`referenced` is every release directory still on disk, in this installation and
in every other, whatever its role — current, previous, staged, or merely
retained. Roles decide what *this* prune may delete; for the exclusion they do
not matter, because every directory present is something `rollback --to` or
`update --to` may install.

The manifests on disk *are* the reference count. No index of images is kept in
state: a second source of truth would be wrong exactly when a machine was
rebuilt by hand, which is the reason `DiscoverProducts` reads the filesystem
rather than an index (list.go:317-322).

### 4.2 When the machine cannot be read, nothing is removed

Removal is skipped entirely, and the report says why, when any of these holds:

- `DiscoverProducts` returns an `Undecidable` directory — one this process
  could not open, which may be an installation;
- a release directory in **any** installation, this one included, has a
  manifest that does not load. `InstalledReleases` skips such a directory for
  listing (prune.go:79-85), which is right for `release list` and wrong here:
  an unreadable manifest names images nobody can enumerate.

Release directories are still pruned; only the image step is withheld. Two
directories the manager itself writes meet the second rule, and both are
intended: the `.staging-*` directory of a fetch in progress (update.go:746),
whose images are about to be pulled and which is the race §7 is about; and a
tree `stage-release` moved aside as unreadable, which it keeps until the next
one needs moving (update.go:742). The consequence is stated rather than hidden:
a broken directory anywhere disables image removal machine-wide until somebody
deletes it, and the report names the directory so somebody can.

### 4.3 The capability

```go
// ImageRemover removes a name from the local image store.
//
// Optional and type-asserted, like ImageInspector and ImageIngester: a runtime
// with no local store has nothing to remove, and a mandatory method would make
// it answer a question it cannot have.
type ImageRemover interface {
	// RemoveImage removes ref from the local store. Never forced. A
	// reference the store refuses because a container uses its image is
	// ErrImageInUse, which the caller reports as kept and does not retry.
	RemoveImage(ctx context.Context, ref string) error
}
```

The Compose adapter answers it with `docker image rm <ref>`, without `-f`. The
response is `ErrImageInUse` when stderr carries `conflict: unable to remove
repository reference`, measured in §2.2; exit status 1 alone is also what an
absent reference returns. Podman's `podman image rm` has the same unforced
semantics, so the Quadlet adapter can implement it rather than stub it — the
condition [0023](0023-runtimes-beyond-compose.md) §6 actually cares about. A
runtime without the capability removes nothing, and the prune says so once.

### 4.4 Order

1. Read the manifests of the releases about to be pruned, and compute `remove`.
2. Remove the release directories, as today.
3. Remove the images in `remove`, one reference at a time.

Directories before images. The reverse order, interrupted, leaves a release on
disk whose images are gone — a rollback target that refuses (0011 decision 20).
This order, interrupted, leaves images nobody references, which is today's
state for every prune and costs only disk.

### 4.5 Failure never fails the prune

A reference that cannot be removed — in use, already gone, the daemon
unreachable — is reported as kept with the runtime's reason, and the prune
continues and exits 0. Image removal is reclamation; the release directories
were the operation. In dev mode's `prune-releases` step this is already the
step's policy (`OnFailure: engine.Continue`).

### 4.6 What is reported

```text
$ morzer release prune --dry-run
would remove 2 release(s): [1.4.0-dev.7.g3be286c 1.4.0-dev.6.g91aa0e2]
would remove 3 image(s):
  registry.example/erp/backend@sha256:4f1c…
  registry.example/erp/backend@sha256:77e0…
  registry.example/erp/worker@sha256:0b9d…
```

```json
{"dry_run": true, "removed": ["1.4.0-dev.7.g3be286c", "1.4.0-dev.6.g91aa0e2"],
 "retained": 3,
 "images": {"removed": ["…"], "kept": [{"ref": "…", "why": "in use by a container"}],
            "skipped": ""}}
```

`dry_run` is added whatever else changes. Without it `removed` reads the same
for a plan and an act (§2), which is a defect in today's output, not a feature
of this one. `images.skipped` carries §4.2's reason when the image step did not
run at all.

### 4.7 Locking

`release prune` takes this installation's deployment lock, as `update`,
`apply` and `rollback` do, and so waits for or refuses beside an update of the
same installation exactly as they do. Dev mode's prune is a step of `update`
and already runs under it. Nothing is taken across installations; §7's race is
the cost, and decision 11 the row that reopens it.

### 4.8 Alternatives considered

- **Lean on the daemon's in-use refusal alone.** Cheapest: try to remove every
  candidate unforced and let the daemon say no. Rejected on the measurement in
  §2.1 — the refusal protects the last name of an image a container uses, and
  another installation's *retained* release has no container, only a name.
- **`docker image prune` after each prune.** Removes dangling or all unused
  images host-wide: other products', the operator's, the volume helper's.
  Rejected as a decision about disk the manager does not own.
- **Remove by image ID, forced.** Deletes bytes under every name at once,
  including under running containers of other workloads. Rejected outright.
- **Keep an image refcount in installation state.** A second record of what the
  release manifests already say, wrong after any hand repair. Rejected for the
  reason `DiscoverProducts` has no index.
- **An opt-in setting.** Considered and not taken for P2: pruning a release
  already says the operator no longer wants it, and a pruned release's images
  cannot be installed by the manager without its directory. Reopens if an
  operator turns out to need them kept — decision 9.

## 5. Tests

- **Suite, with the fake runtime implementing `ImageRemover`** and recording
  calls:
  - one installation, three releases, retention 1 — only the pruned releases'
    private refs are removed, never one the retained or current release names;
  - two installations under one root sharing a digest and a bundled alias —
    pruning in one removes neither while the other's release directory exists,
    whatever that release's role;
  - an `Undecidable` directory, and an unloadable manifest in the *other*
    installation — no image removal is attempted and `images.skipped` says why;
  - directory removal failing — no image removal is attempted;
  - `ErrImageInUse` from the runtime — reported as kept, prune exits 0;
  - a runtime without the capability — nothing removed, one line saying so;
  - `--dry-run` — the same lists, `dry_run: true`, and the fake records no call;
  - `release prune` while another process holds the deployment lock — refused
    as `update` is, nothing removed; and dev mode's prune inside `update` still
    runs, which a prune taking the lock itself would break.
- **Docker lane**, against a real daemon: a pulled digest reference and a
  bundled alias are removed; a reference whose image a stopped container uses
  comes back as `ErrImageInUse`, not as a generic runtime error.
- **Sabotage** of the exclusion (drop another installation from `referenced`)
  must fail the two-installation case — that row is the reason the design is
  not §4.8's first alternative.

## 6. Docs

- `reference/release-commands.md`, `release prune`: what goes with a release,
  what is kept and why, the JSON shape including `dry_run`, and that it takes
  the deployment lock. One paragraph for images leaked by prunes before this
  shipped (decision 13): they are not reclaimed, and the operator who wants
  them back lists the product's repositories with `docker image ls` and
  removes what no remaining release names.
- `operating/several-installations.md`: images are shared, and a prune in one
  installation never removes what another still names.
- `operating/unattended-updates.md`, dev mode: the store no longer grows with
  every update.
- Careful wording: "removed from the image store" means the *name*; the bytes
  go when no other name and no container holds them. Promising freed disk per
  removed reference would be false for shared base layers.

## 7. Risks

- **A race with another installation's update.** Its release is fetched into
  a `.staging-*` directory and renamed into place before its images are pulled
  or ingested (update.go:746-767; `stage-release` precedes `pull-images`), and
  while the staging directory exists §4.2 withholds removal. The window that
  remains is this prune computing `remove` *before* that directory appears and
  removing *after* the other installation pulled or ingested the same
  reference. Its converge then meets a missing image: a re-pull for a pulled
  reference, and for a bundled alias the refusal 0011 decision 20 prescribes,
  which `release ingest` repairs. Accepted for P2, and measured in P1
  (§2.2); decision 11 is where it changes.
- **Non-morzer workloads that use the same image but have no container yet**
  lose the name and re-pull. The daemon protects any that have one (§2.1).
  Named, accepted: the manager pulled that reference for its own release.
- **Discovery reads one root.** `DiscoverProducts` looks under the root the
  command runs with. An installation under the hidden `--root` flag — the
  demos, the acceptance run, a developer's experiment — shares the daemon and
  is invisible to a prune at `/`, and the reverse. Production has no prefix
  (`TargetPrefix` is "empty in production", ops.go:132-139), so the gap is a
  test and development hazard. Named so P2's docker lane does not prune at `/`
  on a machine running a `--root` installation, and accepted otherwise.
- **The fail-safe can be permanent.** One broken release directory anywhere
  disables image removal everywhere (§4.2). Chosen over guessing; mitigated by
  naming the directory in every report.
- **Read as "frees disk".** Shared layers stay while anything uses them. §6's
  wording carries this.

## 8. Decisions

| # | Decision | Grade | Why |
| --- | --- | --- | --- |
| 1 | Images are removed only as part of pruning a release, never by a separate sweep of the store | ASSUMED | The manager knows why it put an image there only through a release; a sweep would judge images it did not place. Ruled by the author 2026-10-16. |
| 2 | Candidates are `RuntimeImageRefs` of the releases this prune removes — pulled refs and bundled aliases — and nothing named only in Compose files | ASSUMED | It is exactly what the manager made the store hold for that release (image.go:320). An undeclared image was never pulled under the manager's identity. |
| 3 | Excluded: every `RuntimeImageRefs` of every release directory remaining in every installation `DiscoverProducts` finds, whatever its role | LOCKED | Any directory present is a `rollback --to` / `update --to` target, and a removed name is a refused offline rollback there (0011 decision 20). Reversing it deletes another installation's ability to roll back. Ruled by the author 2026-10-16. |
| 4 | The daemon's unforced in-use refusal is a guard for containers, not for references; the design may not rely on it in place of decision 3 | LOCKED | Measured (§2.1): removing one of several names succeeds while a container uses the image. Ruled by the author 2026-10-16. |
| 5 | An `Undecidable` directory, or any release manifest on the machine that does not load, withholds all image removal for that prune; directories are still pruned and the report names the cause | LOCKED | An unreadable manifest names images nobody can enumerate; guessing deletes another installation's images. Consequence accepted: one broken directory disables removal machine-wide until it is removed. Ruled by the author 2026-10-16. |
| 6 | Removal is a new optional, type-asserted runtime capability `ImageRemover`; never forced | ASSUMED | 0023 decision 7 lets the port grow methods; optional means a runtime without a store declines rather than stubs, and Podman can implement it, which is 0023 §6's real test. |
| 7 | Order: compute the set from the manifests, remove directories, then images | ASSUMED | Interrupted, the reverse leaves a release whose images are gone; this order leaves only leaked images, which is today's state. |
| 8 | A failed image removal never fails the prune: kept, with the runtime's reason, exit 0 | ASSUMED | Reclamation is not the operation; a prune that failed over disk it could not reclaim would be retried into the same refusal. |
| 9 | On by default on both pruning paths — `release prune` and dev mode's `prune-releases` — with no opt-out in P2; production still never prunes automatically | ASSUMED | Pruning already says the release is unwanted, and the manager cannot install a pruned release's images without its directory. An opt-out is added when an operator asks for one, not before. Ruled by the author 2026-10-16. |
| 10 | `release prune` reports images removed and kept, `--dry-run` lists them, and the JSON gains `dry_run` | ASSUMED | The JSON cannot tell a plan from an act today (release.go:428). Additive keys only, so existing readers keep working. |
| 11 | `release prune` takes its own installation's deployment lock; nothing coordinates with another installation's fetch | ASSUMED | Every other writer of an installation's releases holds that lock, and today prune takes none (§2). Dev mode's `prune-releases` runs inside `update`, which already holds it (update.go:120, :833), so the CLI takes it around `PruneReleases` (release.go:423) rather than the function taking it, which would contend with the lock its caller holds. A machine-wide lock would close §7's window too, but is new machinery for a window nobody has measured; P1 measures it and a real window reopens this row. Was `OPEN`. Ruled by the author 2026-10-16. P1 measured tens of milliseconds per prune (§2.2), and the author ruled 2026-10-19 that this does not reopen the row. |
| 12 | The report names each reference removed and does not distinguish "name removed, bytes kept" from "image deleted"; the docs say a removed name may free no disk | ASSUMED | The daemon reports both (`Untagged:` / `Deleted:`), and what the operator asked for is that the manager stop leaking names. Freed bytes are added when an operator asks for them. Was `OPEN`. Ruled by the author 2026-10-16. |
| 13 | Images of releases pruned before this ships are not reclaimed; the docs say once how to clear them by hand | ASSUMED | Their manifests went with their directories, so nothing names them as the manager's, and finding them means sweeping the store, which decision 1 rules out: a pulled image cannot be told from anyone else's. Bundled aliases (`<repo>:morzer-sha256-<hex>`) could be, since only the manager creates them, but they are not the pulled images the request is about. Ruled by the author 2026-10-16. |
| 14 | **Refines decision 3.** The exclusion compares the names the daemon resolves, not strings: each reference is keyed by its normalized repository and digest, and a bundled alias `R:morzer-sha256-<hex>` is keyed as `R@sha256:<hex>`. A candidate is removed only when no remaining reference has its key, and one whose key cannot be computed is kept | LOCKED | Measured in P1 (§2.2): removing a tag removes the same repository's digest references unless another tag of it stays, so a pruned release's alias took a remaining release's pulled `R@D` with it; and `postgres:17@D`, `postgres@D` and `docker.io/library/postgres@D` are one name to the daemon and three strings to §4.1. String subtraction kept neither promise decision 3 makes. Ruled by the author 2026-10-19. |
| 15 | **Refines decision 8 and §4.5.** A reference already absent from the store counts as removed, not kept: `RemoveImage` returns nil for it, as `IngestImages` treats a name already present as done, and the prune reports it as removed. Kept means the name is still in the store | ASSUMED | Removing an alias removes its repository's digest references on the same image (§2.2), so a prune whose set holds both `A` and `R@D` sees the second removal answer `No such image`. Reporting that as kept would claim a name the store no longer holds. *(2026-10-19, from the build of P2.)* See [logs/prune-release-images.md](../logs/prune-release-images.md) (D-8, attempt 1, 2026-10-19T21:36:20Z, departed). |
| 16 | **Refines decision 9.** Production prunes releases after an update only when the operator sets `update.prune_releases`, with the same `prune-releases` step a dev-mode machine runs. Absent, it never prunes automatically | ASSUMED | An operator who set `retention.releases` had no way to have it applied short of running `release prune` on each machine, and on a fleet that updates unattended, releases and their images filled small disks (#718). The step is dev mode's: last, non-fatal, honouring `retention.releases`, never the current, previous or staged release, and removing the pruned releases' images as `release prune` does. The setting is an update setting, so a desired-state document carries it no more than it carries `retention.releases` (RFC 0057 decision 5, `LOCKED`) (`internal/lifecycle/ops/update.go:911-912`, `internal/lifecycle/ops/settings.go:87`). *(2026-12-12, from #735, for #718; accepted 2026-12-12.)* See [logs/issue-718.md](../logs/issue-718.md) (decision 9, attempt 1, 2026-12-12T14:10:00Z, departed, and the close-out on RFC 0057 decision 5 at 14:12:00Z). |
| 17 | `doctor` reports how many releases are past `retention.releases` as an ok result naming `morzer release prune`, never a warning: keeping them is the operator's decision | ASSUMED | #718 asked for it as information, and `doctor` has no information level: a result is ok, warn or fail, and a warning would change `doctor`'s exit code over the operator's choice. `storage.releases-retained` counts what `PruneReleases` would remove, and on a production machine without `update.prune_releases` also names the setting (`internal/lifecycle/ops/doctor.go:1592`). *(2026-12-12, from #735, for #718; accepted 2026-12-12.)* See [logs/issue-718.md](../logs/issue-718.md) (unlisted, attempt 1, 2026-12-12T14:14:00Z). |

## 9. Phasing

- **P1 — measure.** On a real daemon: what `docker image rm repo@sha256:…`
  does to a pulled image (named by digest, usually untagged) and to a bundled
  alias; the exact in-use conflict output, to pin `ErrImageInUse`; and the
  §7 race window. Ships the measurements in this RFC (§2.1 grows) and nothing
  else. A finding that contradicts decision 3 or 4 halts P2. Done 2026-10-19,
  §2.2; its finding halted P2 until decision 14 answered it.
- **P2 — build.** `ImageRemover` on the port and the Compose adapter; the
  sets, the fail-safe, the order and the report in `PruneReleases`; the
  `dry_run` key; the deployment lock in `release prune`; dev mode's step picks
  it up by calling the same function.
- **Demand-gated.** An opt-out (decision 9); the Quadlet implementation, which
  lands with [0023](0023-runtimes-beyond-compose.md) P3 rather than ahead of it.
