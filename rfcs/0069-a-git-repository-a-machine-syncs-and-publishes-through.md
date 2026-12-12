# RFC 0069 — A git repository a machine syncs and publishes through

- **Status:** ✅ Complete — shipped 2026-12-03 in #506, for 0.22.0. Proposed
  2026-12-03 from #491, and ruled by the author the same day: decisions 7, 8,
  9, 11 and 19 as recommended, 8 as (b) and 9 as (a). Decisions 22 to 37
  record what execution added and where it departed, from
  [logs/rfc-0069-git-target.md](../logs/rfc-0069-git-target.md), accepted by
  the author 2026-12-03. Decisions 38 and 39 record what #748 changed for
  #726, from [logs/issue-726-parts-2-3.md](../logs/issue-726-parts-2-3.md),
  accepted by the author in #750.
- **Scope:** Adds `git+https://` and `git+ssh://` targets that carry what
  [RFC 0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
  moves through an object store: the authority's desired-state documents for
  a machine, and the machine's fleet row and facts. Each writer gets a ref of
  its own in one repository, so nothing conflicts. A sync cycle asks whether
  its ref moved before fetching anything, which makes a 10-second interval
  cheap. `sync.target`, `state publish`, `state ls`, `state facts`,
  `fleet ls` and `fleet publish --target` take the new scheme. Backups never
  do: `backup target add git+…` is refused. **Amends RFC 0057 decision 17**
  (`ASSUMED`) for a git target: its credential reads the whole repository and
  writes the machine's fleet ref, where 0057 scoped a read-only sync
  credential to one installation's prefix. Contract changes: two target
  schemes; `username` and `token` in a target's credentials document; a lower
  `sync.interval` floor for a git target; the sync record keeps the ref tip it
  last read (installation state schema 27); and, with a git `sync.target`, the
  row and facts go there (decision 8). No change to how a document or a row is
  signed, encrypted, verified or ordered, and nothing trusts the git host. Out
  of scope: backups, release sources, host APIs and webhooks, and signed
  commits.
- **Related:** [`internal/ports/target.go`](../internal/ports/target.go)
  (`ObjectStore`, `TargetRef`, `TargetCredentials`);
  [`internal/adapters/target/registry.go`](../internal/adapters/target/registry.go);
  [`internal/lifecycle/ops/sync.go`](../internal/lifecycle/ops/sync.go)
  (`syncCycle`, `fetchDesiredState`, `publishSyncOutcome`);
  [`internal/lifecycle/ops/fleet_publish.go`](../internal/lifecycle/ops/fleet_publish.go)
  (`FleetPublish`, `fleetOrdering`);
  [`internal/lifecycle/ops/state.go`](../internal/lifecycle/ops/state.go)
  (`StatePublish`, `verifiedRow`);
  [`internal/domain/backuptarget.go`](../internal/domain/backuptarget.go)
  (`ParseBackupTarget`, `checkProxies`);
  [`internal/adapters/target/sftp/sftp.go`](../internal/adapters/target/sftp/sftp.go)
  (`hostKeyCallback`); RFCs
  [0026](0026-fleet-as-a-read-model.md),
  [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md),
  [0061](0061-backup-state-a-fleet-can-see.md),
  [0066](0066-reaching-a-backup-target-through-a-proxy.md),
  [0068](0068-a-desired-state-document-names-the-release-a-machine-installs.md).
- **Discussion:** [#491](https://github.com/morzecrew/morzer/issues/491).

---

## 1. Summary

A machine that follows an authority can point `sync.target` at a private git
repository instead of an object store:

```sh
morzer config set sync.target=git+https://github.com/acme/fleet.git sync.credentials=sync_git
morzer config set sync.interval=10s
```

The authority replaces `refs/heads/state/<product>/<installation-id>` with
one parentless commit holding the machine's newest three documents. The
machine replaces `refs/heads/fleet/<product>/<installation-id>` with one
parentless commit holding its row and facts. Inside each tree the files sit
at the keys the object store uses today, and neither ref keeps history. Each
cycle asks the server for its one state ref, and fetches it, shallow, only
when the ref moved. On a host that speaks protocol v2, that makes a 10-second
interval cost one small request per tick. Every signature, serial
and roster check stays as it is: the repository is a transport, as a bucket
is. Backups stay on `file`, `ssh` and `s3` targets.

## 2. Motivation

An object store is a good home for backups and a costly one for a fast
control loop. A following machine lists its documents prefix every
`sync.interval`. Its row and facts go to every backup target on
`fleet.schedule`, which is hourly by default
(`internal/domain/installation.go:994`). Each list and put is a request the
store bills and logs.

- On common stores a LIST is billed at the write rate, like a PUT. A fleet
  that fetches every minute pays per machine per minute, and every request is
  a line in the store's access log.
- The DNS hint (#483, #487) cuts the fetch side to a list per change, and
  needs an acme-dns registration and a resolver. It does nothing for writes.
  A row and its facts are four puts per publish
  (`fleet_publish.go:200-206`, `:253-259`): `facts.age`, its signature,
  `status.json` and its signature.
- These costs set the latency floor. An authority that wants a blocked relay
  reported, judged and answered within a minute or two needs machines to
  publish facts that often, and to fetch that often. `sync.interval` cannot
  go below one minute (`internal/domain/sync.go:329`).

A git host that serves private repositories (GitHub, GitLab, Gitea, a bare
repository over SSH) gives the same three things at no per-request cost for
small repositories: a place to read documents, a place to write rows and
facts, and versioning. Its traffic is also ordinary traffic for a server to
make.

## 3. Current state

Verified at `ec3e05e3`.

- **Sync and fleet use the object half of a target.** `ports.ObjectStore`
  (`internal/ports/target.go:117`) has `PutObject`, `ObjectKeys`,
  `GetObject` and `DeleteObject`. A missing prefix lists nothing, a missing
  key is `fs.ErrNotExist`, and an object is at most `MaxObjectBytes`, 1 MiB
  (`:162`). `file`, `ssh` and `s3` implement it through `blob.Delegate`. One
  registry serves both halves: `target.NewRegistry(localdir.New(),
  sftp.New(), s3.New())` (`internal/cli/root.go:1119`) is wired as both
  `Targets` and `Objects`. Nothing does a conditional put; ordering is
  read-then-write.
- **The sync cycle** (`syncCycle`, `sync.go:156`; `fetchDesiredState`,
  `:400`) works like this:
  - It resolves `sync.target` through the backup-target resolver.
  - It lists `state/<product>/<installation-id>/` (`internal/domain/sync.go:410`)
    and takes the newest serial that has both `<serial>.age` and
    `<serial>.age.minisig` (`newestCompletePair`, `sync.go:510`).
  - A serial equal to the applied or refused one is current. One below
    either is a replay.
  - Then it verifies the signature and its trusted comment (product,
    installation and serial), decrypts, checks the envelope against the
    signature, and checks expiry.
  - A pair rewritten at a serial already applied is never read again: only
    serial order guards against a rewritten object.
  - With a hint set, the timer's tick skips the list while the hint is
    unchanged and the last list is younger than `sync.interval`
    (`sync.go:164-186`). The hint it last saw is kept in the sync record
    (`HintSeen`, `LastFetch`).
- **The row and facts go to backup targets, never to `sync.target`.**
  - `FleetPublish` resolves `inst.Backup.Targets` (`targets.go:30`, `:701`).
  - After a cycle, the outcome is published only when the installation has a
    backup target (`publishSyncOutcome`, `sync.go:141-149`).
  - The fleet timer exists only then (`settings.go:1444`).
  - Keys: `fleet/<product>/<id>/status.json` with `status.json.minisig`, and
    `facts.age` with `facts.age.minisig` (`domain/fleet.go:519`,
    `domain/sync.go:503-510`). The facts are written first, and a failure
    there writes no row.
  - `fleetOrdering` reads the prior row and declines to replace a newer one.
    A read that fails publishes anyway, for a write-only credential
    (`fleet_publish.go:288-333`).
  - The facts task runs again before a scheduled publish
    (`fleet_publish.go:124`).
- **The authority reads the row from the target it writes documents to.**
  `StatePublish` takes the machine's recipient from its verified row on the
  same `--target` (`state.go:187`, `verifiedRow` at `:236`). It keeps the
  newest three pairs (`desiredStateKept`, `:41`), and deletes each signature
  before its document.
- **Schemes are parsed in one place for both uses.** `sync.target` is parsed
  by `ParseBackupTarget` (`backuptarget.go:61`, called from
  `settings.go:468`). Its scheme switch already refuses `http` and `https` as
  "a release source, not a backup target" (`:151`). Any other unknown scheme
  parses, and the registry refuses it later.
- **Proxies are honoured only by `s3`.** `checkProxies`
  (`backuptarget.go:228`) refuses them on any other scheme, with the note
  that "ssh:// needs a SOCKS dialer of its own". `s3/proxy.go` dials only
  through `proxydial`, never direct.
- **Credentials** are the YAML `TargetCredentials` document
  (`ports/target.go:315-349`). It holds an access key pair, region, endpoint,
  `private_key`, `passphrase`, `known_hosts`, and proxy login fields. The SSH
  target requires `known_hosts`, and has no insecure path
  (`sftp.go:448-497`).
- **Nothing speaks git.**
  - `go.mod` has no git library.
  - The only `git` exec is `--version-from-git` in `internal/release/version.go:273`.
  - The tools registry (`internal/infra/tools/registry.go`) has no `git` probe.
- **Timers.** The sync unit ticks at `TimerInterval()`. That is
  `sync.interval`, or the hint interval when a hint is set
  (`domain/sync.go:242`). The floors are 1m and 10s
  (`domain/sync.go:216`, `:329`). systemd adds `RandomizedDelaySec` of a
  third of the period. launchd's `StartInterval` has no jitter.

## 4. Goals / Non-goals

**Goals**

- A machine syncs documents from, and publishes its row and facts to, a
  private git repository on any host that speaks git's smart HTTP or SSH
  protocol.
- A sync interval down to 10 seconds, at one small request per tick while
  nothing changed, on a host that speaks protocol v2.
- One ref per writer: no machine waits on another or races it, and no
  history grows on a machine's ref.
- The authority's commands take a git target, so a product's manager swaps
  targets with no code of its own.
- The same trust: nothing the host serves is believed without the
  signatures, serials and roster that guard an object store.

**Non-goals**

- **Backups to git.** Large, frequent, encrypted blobs bloat a repository
  forever and push hosts past their size limits. A machine syncs through git
  and backs up to a bucket, on their own schedules.
- **Host APIs.** One host's REST endpoints, conditional requests or webhooks
  bind morzer to that host. The git protocol works on every host (§5.10).
- **Trusting commits.** Commit signatures, authors and timestamps are
  metadata a host or anyone with push access can write. Nothing reads them.

## 5. Design

### 5.1 The scheme, and what takes it

`git+https://host/owner/repo.git` and `git+ssh://git@host/owner/repo.git`
(also `git+ssh://host:port/path`). A new parser, `ParseSyncTarget`, accepts
these two schemes and everything `ParseBackupTarget` accepts.

These take it:

- `sync.target`, and `init --sync-target`;
- `state publish`, `state ls` and `state facts` (`--target`);
- `fleet ls <target>`;
- `fleet publish --target`.

`ParseBackupTarget` refuses a git scheme by name: "a git repository carries
sync documents and fleet rows, never backups". So `backup target add` and a
hand-edited installation file both refuse it (decision 1). The registry splits:

- `Objects` holds `file`, `ssh`, `s3` and `git`;
- `Targets`, which backups resolve through, holds the first three only.

### 5.2 Layout: one ref per writer

| Ref | Writer | Tree | Commits |
| --- | --- | --- | --- |
| `refs/heads/state/<product>/<installation-id>` | the authority | `state/<product>/<id>/<serial>.age` and `.age.minisig`, the newest three pairs | one parentless commit per publish, pushed with a lease |
| `refs/heads/fleet/<product>/<installation-id>` | the machine | `fleet/<product>/<id>/status.json`, `status.json.minisig`, `facts.age`, `facts.age.minisig` | one parentless commit per publish, pushed with a lease |

Paths inside a tree are the object store's keys, unchanged. The code that
finds the newest complete pair, or reads a row, keeps working on keys.

A ref is the key's first three segments. A product name and an installation
id are both valid ref components (`domain.ValidateProductName`;
`inst_<ULID>`).

A missing state ref is no document, as an empty prefix is. A missing fleet
ref on publish is created.

Neither ref keeps history (decision 3). An object store holds a machine's
newest three documents and deletes the rest (`desiredStateKept`); a state
ref that kept history would hold every document ever sent to the machine,
for as long as the repository exists, and a later compromise of the
machine's age identity would open all of them. So a publish replaces the
ref with a commit of the files the bucket would hold. A machine fetches
only the tip, and a rewritten or rolled-back ref is caught by the serial
watermark (decision 2). The fleet ref is replaced the same way, so the
history of encrypted facts never grows either.

A host may keep an unreferenced commit, fetchable by its id, until its own
garbage collection. What it keeps is ciphertext and signed rows, as a
bucket with versioning keeps deleted objects. The docs say so.

Each push carries a lease: it names the tip the publish read, and the
server refuses it if the ref moved since (decisions 13 and 21). A replaced
ref is never overwritten blind.

### 5.3 The adapter: the object half, with one batch write

The git adapter implements `ports.ObjectStore` and no `BackupTarget` methods:

- `ObjectKeys(prefix)`: list the ref's tip, fetch the tree at depth 1, and
  return the paths under `prefix`.
- `GetObject(key)`: a blob from the same fetch. A process fetches a ref once
  per command.
- `PutObject`/`DeleteObject`: a commit on the ref.

One publish is four objects, and four commits would be four pushes. So
`ObjectStore` gains a batch write:

```go
// PutObjects writes and deletes keys under one ref as one change where the
// store can (git: one commit, one push), and otherwise in the order given,
// as callers write them today. A nil value deletes the key.
PutObjects(ctx context.Context, ref TargetRef, changes []ObjectChange) error

type ObjectChange struct {
	Key  string
	Data []byte // nil deletes
}
```

- **Object stores:** `blob.Delegate` implements `PutObjects` as today's
  sequential puts and deletes, in the order given.
- **Fleet publish:** passes facts first, then the row, so a bucket sees what
  it sees today.
- **`state publish`:** passes the new pair, then the deletes of the pairs
  past the newest three, signatures before documents.
- **Bounds (decision 14):** a file larger than `MaxObjectBytes` is refused,
  as today. A fetch is bounded twice while it streams, before any tree is
  built:
  - its pack at 16 MiB on the wire;
  - what the pack inflates to: no object past `MaxObjectBytes`, by its
    declared size or by what it actually inflates to, and 16 MiB in all.

  A small pack that inflates to gigabytes is refused like a large one.

### 5.4 Fetching: has the ref moved?

Each cycle starts by asking the server for the one state ref. That is
protocol v2's `ls-refs` with a `ref-prefix`, or the v0 advertisement where a
server speaks no v2. A v0 server cannot narrow its advertisement, and a v2
server may answer with refs outside the prefix, so the client drops every
ref but its own either way. On a v0 server the answer grows with the fleet
(decision 5; §9). Then:

- **The tip is the one recorded at the last read that concluded:** the cycle
  ends there, reported as `skipped: ref unchanged`, as the hint's skip is.
- **The tip moved, or no read concluded since it was recorded:** the cycle
  fetches that ref alone, at depth 1, and goes on exactly as
  `fetchDesiredState` does today.
  - A read concludes with any outcome except `unreachable` or `failed`.
  - The tip is recorded in the sync record beside `LastFetch`, as
    `HintSeen` is (installation state schema 27).
- **The invariant (decision 6):** an unchanged ref never hides a document
  the cycle would act on again. RFC 0068's `pending` release is retried at
  the next cycle, and that cycle reads again whatever the tip.

The rule above takes the hint's place. A git target refuses `sync.hint`,
and with it `hint_interval`, `hint_spread` and `hint_resolver` (decision 7).

### 5.5 Publishing the row and facts

`fleet publish` to a git target does five things in order:

1. Fetch the fleet ref's tip at depth 1, for `fleetOrdering`'s check of the
   prior row. A missing ref is a first publish. A ref that cannot be read
   fails the publish. An object store's "publishes anyway" exists for a
   write-only credential; a git credential reads (§5.7), so a failed read
   is a failure, not a credential that cannot read (decision 21).
2. Build a tree of the four files.
3. Commit it with no parent. The commit's author and committer are
   `morzer <installation-id>` with no address, and its time is the row's
   `published_at`. Nothing else rides in the commit (decision 15).
4. Push the commit to `refs/heads/fleet/<product>/<id>` with a lease on the
   tip step 1 read, or on the ref being absent. Two publishes from one
   machine, the fleet timer's and a cycle's, can then never leave the older
   row last: whichever pushes second finds the ref moved and is refused.
5. On a rejected push, report a failed publish that names the ref and the
   host's message. Nothing is retried within the command; the next publish
   tries again (decision 18).

With a git `sync.target`, the row and facts go there and to no backup
target (decision 8, ruled (b)). The fleet timer exists when the
installation has a backup target or a git `sync.target`, and so does a
cycle's outcome publish. A `fleet publish --target` named by hand still
writes where it is told.

### 5.6 The authority's side

`state publish --target git+…` writes the state ref:

- It reads the machine's verified row from the fleet ref of the same
  repository, as it reads it from the same bucket today.
- It commits the newest three pairs, the new one among them, as one
  parentless commit, and pushes it with a lease on the tip it fetched.
- A push the server rejects because the ref moved is refused: "the state
  ref moved while this ran; run it again". Two authority processes are
  never merged (decision 13).

Listing works the same way for every reader:

- `state ls` and `fleet ls` list `refs/heads/fleet/` with one `ls-refs`,
  and fetch the tips at depth 1 in batches of up to 64 refs, each fetch
  under decision 14's bounds.
  - A batch past a bound is split in half and fetched again.
  - A single ref past it is reported as that installation's unreadable row,
    as a row nobody can read is reported today, and the listing goes on
    (decision 17).
  - One writer's oversized ref cannot hide the rest of the fleet.
- `state ls` also lists `refs/heads/state/`.
- `state facts` fetches the one fleet ref.

### 5.7 Credentials

The secret `sync.credentials` names, and the authority's
`--credentials-file`, hold the same `TargetCredentials` YAML, with two new
fields:

```yaml
# git+https://
username: x-access-token   # optional; default "git"
token: <a token the host issues>
# git+ssh://, as an ssh:// target reads them
private_key: |
  -----BEGIN OPENSSH PRIVATE KEY-----
  ...
passphrase: ...
known_hosts: |
  github.com ssh-ed25519 AAAA...
```

- `known_hosts` is required for `git+ssh://`, through the SSH target's own
  `hostKeyCallback`.
- `git+https://` verifies the server's certificate against the system
  roots. There is no setting that turns that off.
- The token is sent as HTTP basic authentication. It reaches no argv, no
  environment variable, no journal entry and no error message (decision 10).
- **The credential is read-write.** A machine pushes its fleet ref with it.

### 5.8 What the credential reaches

A git host scopes a credential to a repository, not to a ref. So a machine's
credential reads every installation's documents in the repository. They are
encrypted to their machines, but the ref names say which installations
exist. Unless the host restricts refs, the credential can also push to any
ref.

That is what [RFC 0057 decision 17](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
ruled out for an object store, where the sync credential is read-only and
scoped to one prefix. Decision 11 records the amendment. The signatures
bound what a hostile machine can do with that reach:

- **It cannot forge.** It cannot write a document another machine accepts:
  documents are signed by the authority. It cannot write a row the authority
  accepts: rows are checked against the roster's key.
- **It can deny service.** It can delete another machine's state ref, or put
  back an older signed pair. The first reads as "no document". The second is
  refused as a replay. It can force-push another machine's fleet ref with
  that machine's older signed row, which the fleet view shows as stale, or
  delete it, which the roster shows as absent.
- **A replayed row addresses the same machine.** `state publish` takes the
  recipient from the machine's verified row. An older row signed by the
  same key names the same age recipient: the machine's age identity is made
  once, at `init`, and no command replaces it. Once the roster names a key
  rotated by `installation rotate-signing-key`, a row signed with the old
  key no longer verifies. A bucket writer can replay a row today
  (RFC 0057 §5.10); a git credential widens who can.
- **It can read the inventory:** the list of installations, from ref names.

The docs say how to close each gap:

- **On GitHub:** a ruleset lets only the authority's credential push
  `refs/heads/state/**`. A machine then cannot touch documents.
- **Where the inventory matters:** one repository per installation, with the
  authority's credential reaching all of them.

### 5.9 Proxies

`sync.proxy` applies to a `git+https://` target as it does to `s3`:

- Every connection goes through `proxydial`, never direct, and an
  unreachable proxy fails the request.
- The adapter's HTTP transport is built as `s3/proxy.go` builds one:
  `Proxy` nil, `DialContext` refusing, `DialTLSContext` through the proxy.
- A plain-HTTP git server behind a proxy is refused, as plain-HTTP `s3` is.

`git+ssh://` refuses a proxy, as `ssh://` does, through the same
`checkProxies` rule (decision 12).

### 5.10 Alternatives considered

- **GitHub's conditional `GET /repos/{owner}/{repo}/git/ref/…` with
  `If-None-Match`,** which #491 suggests. A 304 does not count against
  GitHub's API rate limit. But it is one host's API, it needs a REST token
  beside the git credential, and GitLab and Gitea differ. `ls-refs` for one
  ref is a single small request on every host that speaks protocol v2. A
host-specific path can be
  added later behind the same "has the ref moved" question, if the generic
  one ever measures too costly.
- **All machines writing one branch.** Every publish then races every other
  machine's: non-fast-forward rejections, retries, and a history of
  encrypted blobs that grows forever. One ref per writer has none of these.
- **One repository per machine, required.** That closes §5.8's inventory gap
  by construction. But it makes the authority manage a repository per
  installation, and a fleet listing becomes a request per machine. It stays
  a deployment choice the docs describe.
- **A `fleet.target` setting of its own.** It is more general than any
  decision 8 option. Nobody has asked to publish rows somewhere other than
  where the authority reads documents, so it is not proposed.
- **Keeping the state ref's history,** as #491 proposed: versioning for free.
  It also keeps every document ever sent to a machine, for the life of the
  repository, where a bucket keeps three. The authority holds the plaintext
  it sent and can version that itself.
- **A plain force push.** A lease costs nothing, and without one, two
  publishes from one machine can leave the older row last.
- **The implementation:** go-git, the host's `git`, or a client of our own.
  Ruled go-git (decision 9).

## 6. Tests

- **Suite tests against git's own server.** A bare repository is served by
  the real `git http-backend` through the standard library's `net/http/cgi`,
  and by `git-upload-pack` and `git-receive-pack` behind an in-process
  `x/crypto/ssh` server. The client is then tested against git itself,
  rather than against its own library's server. The test environment needs
  `git`; a machine running morzer does not (decision 9).
- **What they cover:**
  - fetch, skip and fetch again across a moved ref;
  - a missing state ref read as no document;
  - a rewritten state ref at an applied serial, and a lower serial, refused
    as today;
  - a fleet publish as one commit, with no parent and the four files;
  - two machines publishing concurrently without conflict;
  - two publishes from one machine racing, and the older row never last;
  - a fleet ref that cannot be read failing the publish;
  - `fleetOrdering` declining a newer row read from the ref;
  - `state publish` replacing the ref with one parentless commit of the
    newest three pairs;
  - a moved state ref refused, not merged;
  - the pack bound, and a small pack that inflates past the inflated bound;
  - a listing split around one oversized ref, which is reported unreadable
    while the rest are listed;
  - a server forced to protocol v0, with the client keeping only its ref;
  - a pending release (RFC 0068) retried under an unchanged ref.
- **Refusals:**
  - `backup target add git+https://…` and a hand-edited git backup target;
  - `sync.hint` with a git target;
  - a proxy on `git+ssh://`;
  - `git+ssh://` without `known_hosts`;
  - `sync.interval` below 10s, and below 1m for an object store.
- **Proxies:** through `proxydial`'s test proxies. An unreachable proxy
  fails, and no connection is made direct.
- **Leaks:** the token in no argv, environment, journal, error or support
  bundle. Each output is scanned for it, as sync's tests scan for a secret
  value (`test/suite/sync_test.go:952`).
- **Sabotage:** dropping the skip, dropping the invariant, recording the
  tip before the read concluded, pushing either ref without its lease,
  publishing after a failed read, and dropping the inflated bound. Each
  must make a test fail.
- **Not tested:** GitHub rulesets, which are the host's to enforce and
  morzer cannot see.

## 7. Docs

- `pages/docs/operating/desired-state.md` gains "Syncing through a git
  repository": the layout, credentials and interval, the reach a credential
  has (§5.8) and how to close it, and why backups stay off git.
- `pages/docs/operating/fleet.md` says where the row goes with a git
  `sync.target`.
- A how-to for GitHub: a fine-grained token or deploy keys, and the ruleset
  for `refs/heads/state/**`.
- `pages/docs/reference/` records:
  - the schemes;
  - `username` and `token` in the credentials document;
  - the interval floors;
  - `sync.hint` refused with git;
  - the refusal of `git+…` by `backup target add`.
- `CHANGELOG.md`, under Added.

## 8. Out of scope

- **A git release source or update channel.** Releases have their own
  signed sources (RFC 0016). A repository as a channel would be a separate
  design.
- **Host APIs and webhooks.** See §5.10. Push notification would need the
  machine to accept inbound traffic, which sync was designed never to need.
- **Git LFS, submodules, and anything beyond a commit of four small
  files.**
- **More than one sync target.** One authority, one target, as RFC 0057
  has it.
- **Per-ref credentials.** No host offers them. A ruleset is the host's
  answer, and morzer documents it rather than models it.

## 9. Risks

- **Host throttling.** 1,000 machines at 10 seconds are 100 requests a
  second against one repository. Hosts throttle traffic they judge abusive,
  and do not publish the threshold. A throttled request is `unreachable`,
  changes nothing, and is retried at the next tick. The docs give the
  interval per fleet size as a judgement for the operator, with the hint's
  spread logic as precedent. They do not promise a number.
- **Read as weaker than the bucket.** §5.8 is a real widening of what one
  machine's credential reaches. Mitigated by the signatures (nothing forged
  is accepted), and by the docs naming the ruleset and the
  repository-per-installation layout. Accepted otherwise, as decision 11
  says.
- **A protocol v0 host sends the whole advertisement.** A v0 server cannot
  narrow its answer to one ref, so each tick downloads the name and id of
  every ref in the repository: two per installation. That is roughly
  100 bytes a ref, so 200 KB a tick for 1,000 machines. The client keeps
  only its own ref, so the cost is bandwidth, never correctness. A server on
  git 2.18 or later speaks v2, GitHub and GitLab among them. The docs name v0 as the case for a longer
  interval, or for a repository per installation.
- **A host keeps replaced commits for a while.** A replaced ref's old commit
  stays fetchable by its id until the host collects it. What it holds is
  ciphertext and signed rows (§5.2), and the docs say so.
- **go-git** (decision 9) is a large dependency tree with advisories of its
  own. Its file-backed worktree, where past path-traversal advisories
  lived, is not used. Its fetch must let the inflated bound (decision 14)
  be enforced while the pack streams; where its high-level fetch cannot,
  the pack is read through its scanner.
- **A host that forbids replacing refs under `state/**` or `fleet/**`.**
  Each publish replaces a ref with a commit that does not descend from it,
  which such a host refuses every time. The error names the ref and the
  host's refusal, and the docs say to allow it for those two prefixes.
- **Ten-second ticks spawn a process each.** Each tick is a
  `morzer sync now --unattended` run. The hint's 10-second floor already
  allows the same rate. The skip takes no lock. It reads the installation
  file and makes the one `ls-refs` request.

## 10. Unresolved questions

None. Decisions 7, 8, 9, 11 and 19 were `OPEN`, each with a
recommendation, and were ruled by the author 2026-12-03 as recommended.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Sync and fleet only, never backups.** `git+https://` and `git+ssh://` are accepted by `sync.target`, `state publish`, `state ls`, `state facts`, `fleet ls` and `fleet publish --target`, through `ParseSyncTarget`. `ParseBackupTarget` refuses them by name, so `backup target add` and a hand-edited installation refuse them. The registry backups resolve through never holds the git adapter. Reversing this puts gigabytes of encrypted archives into repositories that keep every byte forever. |
| 2 | `LOCKED` | **Nothing trusts the git host.** Documents keep their signature, trusted comment, serial watermark, envelope and expiry checks. Rows and facts keep the roster's key and `facts_digest` (RFC 0057 decisions 13 and 28). Commits, their signatures, authors and times are never read as evidence. A rewritten or rolled-back ref is caught exactly as a rewritten object is. |
| 3 | `ASSUMED` | **One ref per writer, object-store keys inside, and no history.** `refs/heads/state/<product>/<id>` is the authority's, holding the newest three pairs. `refs/heads/fleet/<product>/<id>` is the machine's, holding its row and facts. Each publish replaces its ref with one parentless commit of the files a bucket would hold. Tree paths are the keys an object store uses (§5.2). A state ref with history would keep every document sent to a machine for the life of the repository, where a bucket keeps three. |
| 4 | `ASSUMED` | **The adapter is an `ObjectStore`, and the interface gains `PutObjects`.** It writes several keys under one ref as one change: one commit and one push on git, today's sequential writes in today's order on `file`, `ssh` and `s3`. Fleet publish and `state publish` call it. |
| 5 | `ASSUMED` | **The generic git protocol only.** One `ls-refs` with a `ref-prefix` (or the v0 advertisement) for the one ref, then a depth-1, single-ref fetch when it moved. Protocol v2 where the server speaks it. The client drops every ref but its own, since a v0 server cannot narrow its answer and a v2 server may not. No host API. |
| 6 | `ASSUMED` | **An unchanged ref skips the read; the tip is recorded only after a read concludes.** Concluding means any outcome but `unreachable` or `failed`. The tip goes in the sync record, installation state schema 27. Invariant: an unchanged ref never hides a document the cycle would act on again, such as RFC 0068's `pending`, which reads again at the next cycle. |
| 7 | `ASSUMED` | **The interval, and the hint.** Recommended: `sync.interval` may go down to 10s with a git target, keeping the 1m floor for object stores. The timer ticks at `sync.interval`. `sync.hint` and its three companions are refused with a git target: at `config set`, at `init`, and in `checkSyncPolicy` for a hand-edited file. A git target's ref check is the hint, and a setting that silently does nothing is worse than a refusal. The alternative is to keep `sync.interval` at 1m and tick at `sync.hint_interval` as the ref-check interval. That reuses the hint's settings under a name that says DNS. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 8 | `ASSUMED` | **Where the row and facts go with a git `sync.target`.** (a) To the git target and to every backup target. This changes nothing for bucket readers, but keeps the bucket puts #491 sets out to remove once `fleet.schedule` is shortened. (b) To the git target only. The authority reads rows where it writes documents (`state.go:187`), so a git authority reads them there anyway, and a bucket stops receiving this machine's row. (c) A `fleet.target` setting, which nobody has asked for (§5.10). Recommended: (b). The fleet timer then exists when there is a backup target or a git `sync.target` (`settings.go:1444`), and so does a cycle's outcome publish (`sync.go:141`). A `fleet publish --target` named by hand still writes where it is told. Was `OPEN`; ruled by the author 2026-12-03: (b), as recommended. |
| 9 | `ASSUMED` | **How morzer speaks git.** (a) go-git, in process, with in-memory storage. The `git+https` transport takes our `http.Client`, so `proxydial` and fail-closed proxies are ours. The SSH transport takes the SSH target's `hostKeyCallback`. The token never leaves the process, and no host tool is needed. Cost: a large dependency tree with advisories of its own. Its file-backed worktree, where past path-traversal advisories lived, would not be used. (b) Exec the host's `git`. A new required tool, probed by preflight and `doctor`, and absent from stock images; a Mac's root may run it only from root's own directories (RFC 0055). The token goes through the environment, which decision 10 forbids, so (b) would have needed an exception to it; and fail-closed proxying is libcurl's and OpenSSH's to get right. (c) A client of our own for `ls-refs`, fetch and receive-pack, over HTTP and `x/crypto/ssh`. No dependency, but packfile reading, deltas included, and pack building become ours forever. Recommended: (a). Was `OPEN`; ruled by the author 2026-12-03: (a), as recommended. |
| 10 | `ASSUMED` | **Credentials.** `TargetCredentials` gains `username` (default `git`) and `token` for `git+https://`. `git+ssh://` reads `private_key`, `passphrase` and a required `known_hosts`, as `ssh://` does. TLS is verified against the system roots, with no opt-out. The token reaches no argv, environment, journal, error message or support bundle. |
| 11 | `ASSUMED` | **Amends RFC 0057 decision 17 (`ASSUMED`) for a git target.** Its credential reads the whole repository and writes the machine's fleet ref, where 0057 scoped a read-only sync credential to one installation's prefix. What a hostile machine gains is in §5.8: no forgery; denial of service by deleting or rewinding refs, caught as no document, replay, stale or absent; and the list of installations. Recommended: accept it. The docs give GitHub's ruleset for `refs/heads/state/**`, and one repository per installation where the inventory matters. The alternative is to refuse a git target unless each installation has a repository of its own. morzer cannot check that, and it makes a fleet listing a request per machine. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 12 | `ASSUMED` | **Proxies.** `sync.proxy` applies to `git+https://` through `proxydial`, fail-closed, built as `s3/proxy.go` is. A plain-HTTP git server with a proxy is refused. `git+ssh://` with a proxy is refused, as `ssh://` is, by `checkProxies`. |
| 13 | `ASSUMED` | **A replaced state ref is pushed with a lease.** `state publish` commits the newest three pairs, the new one among them, as one parentless commit, and pushes it naming the tip it fetched. A push the server refuses because the ref moved is refused, naming the moved ref, and is never merged or retried. Two authority processes never overwrite each other blind. |
| 14 | `ASSUMED` | **Bounds, on the wire and inflated.** A file over `MaxObjectBytes` is refused, as today. A fetch is bounded while it streams, before any tree is built: its pack at 16 MiB, each object at `MaxObjectBytes` by its declared size and by what it actually inflates to, and everything it inflates to at 16 MiB. Three full-size pairs fit, and a small pack that inflates to gigabytes is refused like a large one. |
| 15 | `ASSUMED` | **A fleet commit carries nothing the files do not.** Author and committer `morzer <installation-id>`, with no address; time is the row's `published_at`; no hostname or user. |
| 16 | `ASSUMED` | **A missing ref is empty.** A missing state ref is no document, not an error, as an empty prefix is. A missing fleet ref is created on publish, and is absent to a reader. |
| 17 | `ASSUMED` | **Listings fetch in bounded batches.** `fleet ls` and `state ls` list `refs/heads/fleet/` (and `state/`) with one `ls-refs`, and fetch the tips at depth 1 in batches of up to 64 refs, each under decision 14's bounds. A batch past a bound is split in half and fetched again. A single ref past it is reported as that installation's unreadable row, and the listing goes on, so one writer's oversized ref cannot hide the rest of the fleet. |
| 18 | `ASSUMED` | **Reported as today, with a refusal kept apart from a failure to reach.** A throttled request, or a host that cannot be reached, is `unreachable` for a cycle and changes nothing. A push the host rejects is a failed publish naming the ref and the host's message, not `unreachable`, since a retry will not fix it. No retry within a command; the next tick or publish tries again. |
| 19 | `ASSUMED` | **The fleet row and `doctor`.** Recommended: no fleet row change. The row says nothing about which target carried it today. `doctor`'s sync reachability check runs the same `ls-refs` for a git target, and warns when the fleet ref has not moved in two `fleet.schedule` periods, since a push the host refuses is otherwise silent between publishes. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 20 | `ASSUMED` | **Phasing.** One PR after the rulings, for 0.22.0, with docs and changelog. |
| 21 | `ASSUMED` | **A fleet publish reads first, and pushes with a lease.** It fetches the fleet ref before it writes; a ref that cannot be read fails the publish, where an object store publishes anyway for a write-only credential, since a git credential reads. It pushes naming the tip it read, or the ref's absence, so of two publishes from one machine the second to push finds the ref moved and is refused, and the older row is never left last. |
| 22 | `ASSUMED` | **How the tick asks whether the ref moved.** go-git v5 fetches and pushes. The tick's "has the ref moved" is a protocol v2 `ls-refs` of our own, falling back to the v0 advertisement parsed from the same response, and it accepts only a flush as the end of an answer. Departs from decision 9 (a), under which go-git did all of it. Departed from decision 9 in execution, see logs/rfc-0069-git-target.md (decision 9, 2026-12-03T03:05:00Z and 2026-12-03T08:20:00Z); accepted by the author 2026-12-03. |
| 23 | `ASSUMED` | **A publish downloads the whole ref advertisement,** as every git push does. The docs say so. Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T03:05:00Z, the advertisement a publish downloads); accepted by the author 2026-12-03. |
| 24 | `ASSUMED` | **A listing downloads each machine's facts with its row,** since one commit carries both. Decision 3 stands. Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T03:05:00Z, a listing's facts); accepted by the author 2026-12-03. |
| 25 | `ASSUMED` | **No login in a git URL.** A git target URL carrying a password is refused, naming the credentials document as where a token goes; a `git+https://` URL carries no login. Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T03:05:00Z, a URL with a password; unlisted, 2026-12-03T08:20:00Z, the HTTPS transport); accepted by the author 2026-12-03. |
| 26 | `ASSUMED` | **The HTTPS transport.** A git push needs `report-status`. HTTPS is HTTP/1.1, and a redirect is followed only on the same host. Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T08:20:00Z, the HTTPS transport); accepted by the author 2026-12-03. |
| 27 | `ASSUMED` | **A snapshot of a ref is dropped when the server reports a different tip.** Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T05:10:00Z, a stale snapshot); accepted by the author 2026-12-03. |
| 28 | `ASSUMED` | **What a quiet tick records.** A git tick that reads nothing records that the target answered at most once a minute, and `doctor`'s silence window never drops under three minutes. Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T05:10:00Z, a tick that reads nothing); accepted by the author 2026-12-03. |
| 29 | `ASSUMED` | **A commit's time is the push's,** in whole seconds, and a commit carries nothing the files do not. Departs from decision 15. Departed from decision 15 in execution, see logs/rfc-0069-git-target.md (decision 15, 2026-12-03T05:10:00Z); accepted by the author 2026-12-03. |
| 30 | `ASSUMED` | **`PutObjects` is called where it makes one change.** An object store's fleet publish keeps its per-object report. Departs from decision 4. Departed from decision 4 in execution, see logs/rfc-0069-git-target.md (decision 4, 2026-12-03T05:10:00Z); accepted by the author 2026-12-03. |
| 31 | `ASSUMED` | **`doctor` and an old row on a git target.** `doctor` warns when the row on a git target is older than two `fleet.schedule` periods. Departs from decision 19, which changed nothing in `doctor` but its reachability check. Departed from decision 19 in execution, see logs/rfc-0069-git-target.md (decision 19, 2026-12-03T05:10:00Z); accepted by the author 2026-12-03. |
| 32 | `ASSUMED` | **`git+ssh` and proxies.** A `git+ssh` target takes no configured proxy; its tick, fetch and push honour `ALL_PROXY` in the environment, as go-git dials. Departs from decision 12. Departed from decision 12 in execution, see logs/rfc-0069-git-target.md (decision 12, 2026-12-03T05:10:00Z, superseded by the entry at 2026-12-03T08:20:00Z); accepted by the author 2026-12-03. |
| 33 | `ASSUMED` | **When an unchanged ref is read again.** While the last read did not conclude, as §5.4 says; for a pending release in force and an expiry not yet recorded; and once after the applied document expires. A ref that vanished is not recorded, and changing the authority or the target forgets the tip. The first of these was built otherwise before its entry was written, the log's one drift. Departs from decision 6. Departed from decision 6 in execution, see logs/rfc-0069-git-target.md (decision 6, 2026-12-03T08:20:00Z, drift; decision 6, 2026-12-03T08:20:00Z; decision 6, 2026-12-03T10:30:00Z); accepted by the author 2026-12-03. |
| 34 | `ASSUMED` | **Bounds on a write as on a fetch.** A fetch's tree walk, a listing's total and a write's size are bounded, and a git write is held to every bound a fetch enforces: bytes, tree entries and objects. Departs from decision 14. Departed from decision 14 in execution, see logs/rfc-0069-git-target.md (decision 14, 2026-12-03T08:20:00Z and 2026-12-03T10:15:00Z); accepted by the author 2026-12-03. |
| 35 | `ASSUMED` | **A `git+ssh` session's bounds.** Its setup is bounded by the command and two minutes, and each listing, fetch and push by five. Its advertisement is as large as the pinned host sends. Added by execution, see logs/rfc-0069-git-target.md (unlisted, 2026-12-03T08:20:00Z, 2026-12-03T10:15:00Z and 2026-12-03T11:05:00Z, a git+ssh session's bounds); accepted by the author 2026-12-03. |
| 36 | `ASSUMED` | **Every reader finds a git `sync.target`.** Every reader of rows and documents finds a git `sync.target` as `fleet publish` does, with its credential and route. Departs from decision 8. Departed from decision 8 in execution, see logs/rfc-0069-git-target.md (decision 8, 2026-12-03T08:20:00Z); accepted by the author 2026-12-03. |
| 37 | `ASSUMED` | **What a publish through git prunes.** Every pair past the newest three and every lone object, the ref being written whole. Departs from decision 13. Departed from decision 13 in execution, see logs/rfc-0069-git-target.md (decision 13, 2026-12-03T08:50:00Z); accepted by the author 2026-12-03. |
| 38 | `ASSUMED` | **What a git write's pack carries.** A write's pack leaves out every blob the tip it leases holds, as this command read it: the repository holds them, reachable from that tip, and a push the lease refuses lands nothing. Trees and the commit always go. No delta is made against the tip's blobs: go-git's encoder deltas only within a pack, and a row is about 4 KB. Measured against git's own server, with the facts unchanged and a row signed with both keys, the bytes pushed per publish round fell from 11,370 to 7,357 for 1 row, from 119,124 to 81,152 for 10 and from 1,206,432 to 809,417 for 100, about a third, all of it the facts and their signatures. Chaining each commit to the last, so the server could delta them, was not built, and decision 3 stands: a chain keeps everything ever pushed reachable, and nothing on the wire would shrink (`internal/adapters/target/gitrepo/pack.go:244`; `internal/adapters/target/gitrepo/gitrepo.go:302`). Added by execution, see logs/issue-726-parts-2-3.md (unlisted, 2026-12-12T20:52:30Z, the git target's pack; decision 3, 2026-12-12T20:53:00Z, resolved); accepted by the author 2026-12-13. |
| 39 | `ASSUMED` | **A write that empties a ref deletes it.** A write that leaves no file under a ref deletes the ref, one that already held none included, leased on the tip it read as every write is: refused, naming the moved ref, if another writer moved it since the read. A deletion carries no pack, and a later write makes the ref again. A host that protects fleet or state refs lets the credentials that write them delete them too. A removal left a commit of an empty tree, so a removed installation's fleet ref stayed, listed and fetched by every `fleet ls` and named in every v0 advertisement (`internal/adapters/target/gitrepo/gitrepo.go:341`; `internal/adapters/target/gitrepo/remote.go:417`). Added by execution, see logs/issue-726-parts-2-3.md (unlisted, 2026-12-12T20:53:30Z, amended by the unlisted entry at 21:39:30Z, the review of #748); accepted by the author 2026-12-13. |

## 12. Phasing

One PR after the rulings, for 0.22.0. It holds:

- the parser split and the backup refusal;
- `PutObjects` on every object store;
- the git adapter;
- the sync record's tip;
- the interval and hint rules;
- where the row goes;
- the authority's commands;
- docs, changelog and tests.

Nothing in it is useful alone. A git target that syncs but cannot publish
leaves the authority blind, and `state publish` needs the row to address the
document.
