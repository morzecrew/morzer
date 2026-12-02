# RFC 0069 — A git repository a machine syncs and publishes through

- **Status:** 📝 Draft — proposed 2026-12-03 from #491; decisions 7 to 11 and
  19 await the author's ruling, each with a recommendation.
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

The authority commits each machine's documents to
`refs/heads/state/<product>/<installation-id>`. The machine force-pushes its
row and facts, as one parentless commit, to
`refs/heads/fleet/<product>/<installation-id>`. Inside each commit's tree the
files sit at the keys the object store uses today. Each cycle asks the server
for its one state ref, and fetches it, shallow, only when the ref moved, so a
10-second interval costs one small request per tick. Every signature, serial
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
  nothing changed.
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
| `refs/heads/state/<product>/<installation-id>` | the authority | `state/<product>/<id>/<serial>.age` and `.age.minisig`, the newest three pairs | fast-forward, with history |
| `refs/heads/fleet/<product>/<installation-id>` | the machine | `fleet/<product>/<id>/status.json`, `status.json.minisig`, `facts.age`, `facts.age.minisig` | one parentless commit, force-pushed each publish |

Paths inside a tree are the object store's keys, unchanged. The code that
finds the newest complete pair, or reads a row, keeps working on keys.

A ref is the key's first three segments. A product name and an installation
id are both valid ref components (`domain.ValidateProductName`;
`inst_<ULID>`).

A missing state ref is no document, as an empty prefix is. A missing fleet
ref on publish is created.

The state ref keeps history: versioning comes free, and the authority may
squash or rewrite it. A machine fetches only the tip, and a rewritten ref is
caught by the serial watermark (decision 2).

The fleet ref keeps none. A publish replaces it, so the history of encrypted
facts never grows. A host that keeps unreferenced objects for a while holds
ciphertext and signed rows, and nothing else.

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
- **Bounds:** a file larger than `MaxObjectBytes` is refused, as today. A
  fetched pack larger than 16 MiB is refused before it is read whole
  (decision 14).

### 5.4 Fetching: has the ref moved?

Each cycle starts by asking the server for the one state ref. That is
protocol v2's `ls-refs` with a `ref-prefix`, or the v0 advertisement where a
server speaks no v2. Then:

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
   prior row. A ref that cannot be read publishes anyway, as today.
2. Build a tree of the four files.
3. Commit it with no parent. The commit's author and committer are
   `morzer <installation-id>` with no address, and its time is the row's
   `published_at`. Nothing else rides in the commit (decision 15).
4. Push `+<commit>:refs/heads/fleet/<product>/<id>`.
5. On a rejected push, report it as an unreachable target is reported.
   Nothing is retried within the command.

Where the row goes, with a git `sync.target`, is decision 8.

### 5.6 The authority's side

`state publish --target git+…` writes the state ref:

- It reads the machine's verified row from the fleet ref of the same
  repository, as it reads it from the same bucket today.
- It commits the new pair and the prune on top of the tip it fetched, and
  pushes without force.
- A push the server rejects because the ref moved is refused: "the state
  ref moved while this ran; run it again". Two authority processes are
  never merged (decision 13).

Listing works the same way for every reader:

- `state ls` and `fleet ls` list `refs/heads/fleet/` with one `ls-refs`,
  and fetch every tip at depth 1 in one request.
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
  ref is a single small request on every host. A host-specific path can be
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
- **The implementation:** go-git, the host's `git`, or a client of our own.
  That is decision 9.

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
  - `fleetOrdering` declining a newer row read from the ref;
  - `state publish` pruning to three in one commit;
  - a moved state ref refused, not merged;
  - the 16 MiB pack bound;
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
  tip before the read concluded, and pushing the state ref with force. Each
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
- **A new dependency or a new host tool** (decision 9). go-git is a large
  dependency tree with its own advisories. A host `git` is a new required
  tool on every machine, under RFC 0055's root-path rules on a Mac. A client
  of our own is a protocol we maintain forever.
- **A host that forbids force pushes on `fleet/**`.** The publish is then
  refused every time. The error names the ref and the host's refusal, and
  the docs say to exempt `fleet/**`.
- **Ten-second ticks spawn a process each.** Each tick is a
  `morzer sync now --unattended` run. The hint's 10-second floor already
  allows the same rate. The skip takes no lock and reads only the
  installation file.

## 10. Unresolved questions

Decisions 7 to 11 and 19, below, each with a recommendation.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Sync and fleet only, never backups.** `git+https://` and `git+ssh://` are accepted by `sync.target`, `state publish`, `state ls`, `state facts`, `fleet ls` and `fleet publish --target`, through `ParseSyncTarget`. `ParseBackupTarget` refuses them by name, so `backup target add` and a hand-edited installation refuse them. The registry backups resolve through never holds the git adapter. Reversing this puts gigabytes of encrypted archives into repositories that keep every byte forever. |
| 2 | `LOCKED` | **Nothing trusts the git host.** Documents keep their signature, trusted comment, serial watermark, envelope and expiry checks. Rows and facts keep the roster's key and `facts_digest` (RFC 0057 decisions 13 and 28). Commits, their signatures, authors and times are never read as evidence. A rewritten or rolled-back ref is caught exactly as a rewritten object is. |
| 3 | `ASSUMED` | **One ref per writer, with object-store keys inside.** `refs/heads/state/<product>/<id>` is the authority's, with history. `refs/heads/fleet/<product>/<id>` is the machine's, one parentless commit force-pushed per publish. Tree paths are the keys an object store uses (§5.2). |
| 4 | `ASSUMED` | **The adapter is an `ObjectStore`, and the interface gains `PutObjects`.** It writes several keys under one ref as one change: one commit and one push on git, today's sequential writes in today's order on `file`, `ssh` and `s3`. Fleet publish and `state publish` call it. |
| 5 | `ASSUMED` | **The generic git protocol only.** One `ls-refs` (or v0 advertisement) for the one ref, then a depth-1, single-ref fetch when it moved. Protocol v2 where the server speaks it. No host API. |
| 6 | `ASSUMED` | **An unchanged ref skips the read; the tip is recorded only after a read concludes.** Concluding means any outcome but `unreachable` or `failed`. The tip goes in the sync record, installation state schema 27. Invariant: an unchanged ref never hides a document the cycle would act on again, such as RFC 0068's `pending`, which reads again at the next cycle. |
| 7 | `OPEN` | **The interval, and the hint.** Recommended: `sync.interval` may go down to 10s with a git target, keeping the 1m floor for object stores. The timer ticks at `sync.interval`. `sync.hint` and its three companions are refused with a git target: at `config set`, at `init`, and in `checkSyncPolicy` for a hand-edited file. A git target's ref check is the hint, and a setting that silently does nothing is worse than a refusal. The alternative is to keep `sync.interval` at 1m and tick at `sync.hint_interval` as the ref-check interval. That reuses the hint's settings under a name that says DNS. |
| 8 | `OPEN` | **Where the row and facts go with a git `sync.target`.** (a) To the git target and to every backup target. This changes nothing for bucket readers, but keeps the bucket puts #491 sets out to remove once `fleet.schedule` is shortened. (b) To the git target only. The authority reads rows where it writes documents (`state.go:187`), so a git authority reads them there anyway, and a bucket stops receiving this machine's row. (c) A `fleet.target` setting, which nobody has asked for (§5.10). Recommended: (b). The fleet timer then exists when there is a backup target or a git `sync.target` (`settings.go:1444`), and so does a cycle's outcome publish (`sync.go:141`). A `fleet publish --target` named by hand still writes where it is told. |
| 9 | `OPEN` | **How morzer speaks git.** (a) go-git, in process, with in-memory storage. The `git+https` transport takes our `http.Client`, so `proxydial` and fail-closed proxies are ours. The SSH transport takes the SSH target's `hostKeyCallback`. The token never leaves the process, and no host tool is needed. Cost: a large dependency tree with advisories of its own. Its file-backed worktree, where past path-traversal advisories lived, would not be used. (b) Exec the host's `git`. A new required tool, probed by preflight and `doctor`, and absent from stock images; a Mac's root may run it only from root's own directories (RFC 0055). The token goes through the environment, and fail-closed proxying is libcurl's and OpenSSH's to get right. (c) A client of our own for `ls-refs`, fetch and receive-pack, over HTTP and `x/crypto/ssh`. No dependency, but packfile reading, deltas included, and pack building become ours forever. Recommended: (a). |
| 10 | `ASSUMED` | **Credentials.** `TargetCredentials` gains `username` (default `git`) and `token` for `git+https://`. `git+ssh://` reads `private_key`, `passphrase` and a required `known_hosts`, as `ssh://` does. TLS is verified against the system roots, with no opt-out. The token reaches no argv, environment, journal, error message or support bundle. |
| 11 | `OPEN` | **Amends RFC 0057 decision 17 (`ASSUMED`) for a git target.** Its credential reads the whole repository and writes the machine's fleet ref, where 0057 scoped a read-only sync credential to one installation's prefix. What a hostile machine gains is in §5.8: no forgery; denial of service by deleting or rewinding refs, caught as no document, replay, stale or absent; and the list of installations. Recommended: accept it. The docs give GitHub's ruleset for `refs/heads/state/**`, and one repository per installation where the inventory matters. The alternative is to refuse a git target unless each installation has a repository of its own. morzer cannot check that, and it makes a fleet listing a request per machine. |
| 12 | `ASSUMED` | **Proxies.** `sync.proxy` applies to `git+https://` through `proxydial`, fail-closed, built as `s3/proxy.go` is. A plain-HTTP git server with a proxy is refused. `git+ssh://` with a proxy is refused, as `ssh://` is, by `checkProxies`. |
| 13 | `ASSUMED` | **The state ref is pushed fast-forward, never forced.** `state publish` commits the new pair and the prune past the newest three onto the tip it fetched. A rejected push is refused, naming the moved ref, and is never merged or retried. An authority that wants a short history rewrites the ref itself. Machines need only the tip. |
| 14 | `ASSUMED` | **Bounds.** A file over `MaxObjectBytes` is refused, as today. A fetched pack over 16 MiB is refused before it is read whole. Three full-size pairs fit under the bound, and a server cannot make a machine buffer more than that. |
| 15 | `ASSUMED` | **A fleet commit carries nothing the files do not.** Author and committer `morzer <installation-id>`, with no address; time is the row's `published_at`; no hostname or user. |
| 16 | `ASSUMED` | **A missing ref is empty.** A missing state ref is no document, not an error, as an empty prefix is. A missing fleet ref is created on publish, and is absent to a reader. |
| 17 | `ASSUMED` | **Listings fetch in one request.** `fleet ls` and `state ls` list `refs/heads/fleet/` (and `state/`) with one `ls-refs`, and fetch every tip at depth 1 in one fetch. |
| 18 | `ASSUMED` | **Reported as today.** A rejected push, a throttled request, or a host that cannot be reached is `unreachable` for a cycle, and a failed publish for `fleet publish`, with the host's message. No retry within a command; the next tick tries again. |
| 19 | `OPEN` | **The fleet row and `doctor`.** Recommended: no fleet row change. The row says nothing about which target carried it today. `doctor`'s sync reachability check runs the same `ls-refs` for a git target, and warns when the fleet ref has not moved in two `fleet.schedule` periods, since a push the host refuses is otherwise silent between publishes. |
| 20 | `ASSUMED` | **Phasing.** One PR after the rulings, for 0.22.0, with docs and changelog. |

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
