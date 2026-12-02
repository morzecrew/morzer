# RFC 0068 — A desired-state document names the release a machine installs

- **Status:** ✅ Complete — shipped 2026-12-02 in #501, for 0.21.0. Proposed
  2026-12-02 from #488, and ruled by the author the same day: decisions 6 and
  12–23 as recommended, 6 as (b) and 23 as (a). Decisions 24 to 37 record what
  execution added, where it narrowed decision 5 (row 27) and departed from
  decision 7 (row 34), and the order of the checks as built (row 30), from
  [logs/rfc-0068-release.md](../logs/rfc-0068-release.md), accepted by the
  author 2026-12-02.
- **Scope:** Lets an authority's desired-state document
  ([RFC 0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md))
  carry a `release` section: either a version the machine installs, or `hold`,
  which stops the update timer installing anything. The machine installs only
  a release its own `update.channel` offers, signed by its pinned vendor key,
  and never an older one, through the same path as `morzer update --to`. It
  does so only on a machine whose operator set `sync.allow_release` locally.
  **Amends RFC 0057 decision 5 (`LOCKED`) and §5.6**, which keep `release.*`
  and `update.*` out of a document's reach. Contract changes: the document
  gains `release`; a machine setting `sync.allow_release`; installation state
  records the named release's outcome; the fleet row's `sync` block reports it.
  No change to how a release is signed, fetched, verified, staged or
  installed, and no new install path. Out of scope: naming a bundle, URL,
  source or digest; going back; changing a machine's channel; ordering
  machines against each other.
- **Related:** [`internal/lifecycle/ops/sync.go`](../internal/lifecycle/ops/sync.go)
  (`syncCycle`, `listCycle`, `sortManaged`);
  [`internal/lifecycle/ops/update.go`](../internal/lifecycle/ops/update.go)
  (`Update`, `UpdateOptions.To`, `.Channel`, `.AllowOlder`);
  [`internal/lifecycle/ops/channel.go`](../internal/lifecycle/ops/channel.go)
  (`RunUnattended`);
  [`internal/domain/fleet.go`](../internal/domain/fleet.go) (`FleetSync`,
  `FleetRow.Staged`);
  [`internal/domain/attestation.go`](../internal/domain/attestation.go)
  (`AttestedDesiredState`);
  [`pages/docs/reference/desired-state.md`](../pages/docs/reference/desired-state.md)
  ("What a document can never change");
  [0016](0016-update-checking-and-unattended-updates.md) (staging, the
  auto-apply gate);
  [0037](0037-freshness-of-a-signed-release.md) (never older, the signed
  index);
  [0040](0040-keeping-an-installation-down.md) (no install while stopped);
  [0044](0044-configuration-drift-an-operator-can-see.md) (no unattended
  install over a hand edit);
  [0058](0058-values-a-document-gives-the-release-an-installation-updates-to.md)
  (pending values for the staged release);
  [0026](0026-fleet-as-a-read-model.md) (the fleet row).
- **Discussion:** #488.
- **Origin:** dotdash, whose manager signs every machine's document and reads
  every machine's row, and still has its operator log into each machine to
  install a staged release.

---

## 1. Summary

A desired-state document can name the release its machine installs:

```yaml
release:
  version: 0.25.0     # install this, from this machine's own channel
# or
release:
  hold: true          # the update timer installs nothing while this holds
```

The machine acts on it only if its operator set `sync.allow_release`, and
only for a release the machine could stage from its own `update.channel`:
signed by a vendor key it pins, offered by the channel when the install
starts, and not older than what it runs. The authority chooses *when*, never
*which*: it can't name a bundle, a URL or a digest, and it can't go back. The
install is `update --to`, with its pre-update backup and its rollback on
failure, with every refusal `update` makes, and with the update timer's own
gate unless the machine's operator lifted it (decision 6). A refused release is reported in the fleet row and
leaves the rest of the document applied. With this, an authority can roll a
release out in waves: name it for some machines, read their rows, then name it
for the next, and hold the rest if a wave fails.

## 2. Motivation

An authority can change every managed parameter, secret, profile and domain of
every machine it follows, but not the release. "What a document can never
change" ([desired-state.md](../pages/docs/reference/desired-state.md))
lists `release.*` and `update.*`. A machine updates in one of two ways:

- **An operator runs `morzer update --to <version>`** on it, over SSH, one
  machine at a time. The authority exists so that this isn't needed.
- **The update timer installs it, with `update.auto_apply`.** That covers only
  releases declaring `rollback_safe: true` and a database stance (RFC 0016
  §5.3). Each machine's timer fires on its own, so nothing orders a fleet, and
  a failure on the first machine doesn't stop the next.

dotdash's manager sees every machine's row: the release it runs, and the one
it has `staged`. "Staged 0.23.0" sits on its machines page until the operator
logs into each machine. Releases that need an order (the manager first, then
one kind of machine, then another), or a step first (a secret set before the
release that reads it), can't be left to `auto_apply` at all.

## 3. Current state

Verified against `main` at 0279b3a2:

- **A document can't touch the release.** RFC 0057 decision 5 (`LOCKED`) has
  morzer forbid trust, update, sync, policy, recipient and target settings
  whatever a release declares. §5.6 limits settings to
  `installation.profile` and `installation.domains`, and refuses a document
  naming anything else **whole**. `sortManaged`
  ([`sync.go:532`](../internal/lifecycle/ops/sync.go)) is that refusal, as
  `SyncUnmanageable`.
- **A document already reaches the staged release.** Names that only the
  staged release manages are kept as pending values and taken by the next
  update, manual or unattended (RFC 0058). The row names the staged release
  (`FleetRow.Staged`, [`fleet.go:97`](../internal/domain/fleet.go)).
- **`update --to <version>`** installs a release already in the store
  (`UpdateOptions.To`). It refuses one older than the installed release
  unless `--allow-older` is passed, per run and journalled (RFC 0037 decision
  4). An operator's update reads no signed index; an unattended one names its
  `Channel`, and the index is judged under the lock (RFC 0037 decision 3).
- **The update timer** (`RunUnattended`,
  [`channel.go:599`](../internal/lifecycle/ops/channel.go)) always stages.
  It installs only with `update.auto_apply` and the gate: `rollback_safe`, a
  readable `database_schema_produces`, `policy.require_signature` with keys,
  and the pre-update backup on (RFC 0016 §5.3). It installs nothing:
  - while the installation is stopped (RFC 0040 decision 9);
  - behind an expired index, or one that names another release (RFC 0037
    decision 3);
  - while a configuration file differs from what the release renders (RFC
    0044 decision 4).

  A candidate that failed once isn't tried again.
- **A document's cycle** is one `config apply` operation, whose record step
  commits the applied serial with the change (RFC 0057 decision 25). Its
  attestation names the document (`AttestedDesiredState`,
  [`attestation.go:117`](../internal/domain/attestation.go)).

## 4. Goals / Non-goals

**Goals**

- An authority names, per machine, the release it installs, among those the
  machine's own channel offers, or holds it where it is.
- Every gate an operator's `update` keeps still holds, and the machine's
  operator decides whether its release can be moved from elsewhere at all.
- The authority learns from the row what became of each named release.

**Non-goals**

- **Naming a bundle, a URL, a source or a digest.** The vendor's signature and
  the machine's channel decide which releases exist; the authority only picks
  among them.
- **Going back.** A document never passes `--allow-older`; `morzer rollback`
  stays a local act.
- **Changing `update.channel`**, the signing keys or `policy.*`: all local, by
  RFC 0057 decision 5, unchanged.
- **Ordering machines against each other.** morzer acts on one machine's
  document at a time. Waves are the authority's to sequence, from the rows.
- **A new install path.** The named release goes through `update --to`.

## 5. Design

### 5.1 The document's `release` section

```yaml
api_version: selfhost/v1alpha1
kind: desired-state
product: dotdash-relay
installation: inst_01M72B61SSWFT54B6KTJC26YD0
serial: 1794310000456
issued_at: 2026-12-02T12:00:00Z
expires_at: 2026-12-09T12:00:00Z
release:
  version: 0.25.0
parameters:
  dotdash_servers: example.com,b.example.com
secrets:
  dotdash_new_key: …       # a secret 0.25.0 reads, set in the same document
```

- `release` holds exactly one of `version` (a semver) or `hold: true`. Both,
  neither, or another key is an invalid document, refused whole as any
  invalid document is.
- Documents are cumulative (RFC 0057 decision 24). A document without
  `release` says nothing about the release: the timer behaves as it does
  today, and an earlier `hold` is lifted.
- `release` is not a setting. It doesn't enter the release's `managed` list,
  and a release can't make it manageable or unmanageable: whether a machine's
  release may be moved from elsewhere is its operator's decision (§5.2).

### 5.2 The machine's switch

`sync.allow_release`, a local setting like everything under `sync.*`, `off` by
default. As decision 6 is ruled, it takes two more values: `gated`, where a
named release must pass the update timer's own gate, and `ungated`, where it
needn't. Either is refused unless `policy.require_signature` is on with at
least one signing key, as `update.auto_apply` is (RFC 0016 §5.3): a release
moved from elsewhere is only ever one a pinned vendor key signed.

With it off, a document carrying `release`, a version or a hold, has that
section refused, as `not-allowed`, and the rest applied (decision 14). A hold
binds nothing on a machine that didn't allow the authority its release
(decision 10).

### 5.3 What a document can name

The version must be one this machine would stage from its own
`update.channel`. It is resolved and verified as `update --stage` does, with
the vendor's signature against `policy.signing_keys`, the channel's signed
index where the key is pinned (RFC 0037), and the digest. The authority picks
when, among what the vendor offers:

- **Never older than the installed release.** A document can't pass
  `--allow-older` (decision 3).
- **Only what the channel offers now** (decision 16): the release the channel
  currently points at. One the channel has moved past is refused, staged or
  not.
- **The vendor's freshness signal holds** (decision 20): behind an expired
  index, or one naming another release, nothing named is installed.

These hold when the document is applied and again right before the install
(§5.4), since the channel can move, or its index expire, while the install
waits. A version that fails any of them is refused, as `not-offered`, `older`
or `index-expired`, and the machine stays where it is.

The installed release is the one exception: naming it is never refused,
whatever the channel offers now, and reports `installed` (decision 8).

### 5.4 Installing it

Within one sync cycle, after the document is verified and decrypted:

1. **Stage the named release**, if it isn't installed or staged already.
2. **Apply the configuration part** as today's one `config apply` operation.
   Names only the named release manages become pending values (RFC 0058), so
   a document can set a secret in the same breath as naming the release that
   reads it (decision 13).
3. **Install it**: `update --to <version>`, taking the pending values. It
   names the channel, as the timer's install does, so under the lock and
   right before installing, the channel's signed index (where the key is
   pinned) is judged again and the version must still be the one the channel
   offers (decisions 16 and 20). An operator's `update --to` skips that
   check; this path doesn't. Then the pre-update backup (decision 23), its
   preflight, `upgrade_from`, `min_manager_version`, and the rollback a
   failed update gets. Its journal and its attestation name the document
   (decision 19).

The update timer's unattended gate (`rollback_safe`, a readable
`database_schema_produces`) applies here unless the machine's operator set
`sync.allow_release=ungated` (decision 6, ruled (b)). The install runs on the
sync timer with nobody at the machine, and a release whose migration the
previous one can't read leaves the restore after a late failure to nobody.
Yet the releases an authority most needs to order are often the ones that
aren't `rollback_safe`, so whoever answers for that machine's restore
decides, where no document reaches. A release the gate stops is refused as
`gate`.

The pre-update backup is required on this path (decision 23): while the
machine skips it (`policy.skip_backup_before_update`), a named release is
refused as `no-backup`, as `auto_apply` is refused (RFC 0016 §5.3).

What still holds the install back, as the timer's own install is held back,
reported as `pending` with the cause (decision 7):

- a stopped installation (RFC 0040 decision 9): cause `stopped`;
- a configuration file that differs from what the release renders (RFC 0044
  decision 4): cause `drift`;
- an operation waiting for a person: cause `waiting`.

The install happens at the first cycle after the cause clears. A named
version that failed and rolled back isn't tried again under the same serial;
a newer document naming it again is a new decision, and is tried.

A document naming the installed release changes nothing, and reports
`installed`, whatever the channel offers now (decision 8).

### 5.5 `hold`

`hold: true` stops the update timer installing anything, `auto_apply` or not,
for as long as the newest applied document carries it (decisions 12 and 21),
on a machine with `sync.allow_release` on. The timer still stages and
notifies, so the authority's row still shows what is waiting. An operator at
the machine can still run `morzer update`: a hold binds the timer, not a
person, and the journal notes the update ran under a hold.

Where `sync.allow_release` is off, a hold is refused as `not-allowed`, as a
named version is, and the timer is what it is today (decision 10).

### 5.6 With the update timer

While the newest applied document names a version or holds, on a machine
with `sync.allow_release` on, the authority owns the release: the timer
stages, and `auto_apply` installs nothing (decision 15). Without a `release`
section, or with one refused as `not-allowed`, the timer is what it is today.

### 5.7 Reported back

The installation state records the outcome of the newest document's
`release`, and the fleet row's `sync` block carries it (decision 18):

```json
"sync": {
  "release": {"version": "0.25.0", "state": "pending", "cause": "drift", "at": "2026-12-02T12:04:10Z"},
  "…": "…"
}
```

| `state` | Meaning |
|---|---|
| `installed` | The named version runs; already did, or now does. |
| `pending` | Accepted and held back; `cause` says by what: `stopped`, `drift` or `waiting`. |
| `held` | `hold: true` is in force. |
| `refused` | Not installed; `class` says why: `not-allowed`, `not-offered`, `older`, `index-expired`, `gate`, `no-backup`, `upgrade-from`, `preflight`, `failed`. |

Never a release's notes or an error's text, as a document's refusal names a
class and the names involved (RFC 0057 decision 23).

### 5.8 What a refusal refuses

A refused `release` refuses that section alone: the document's parameters,
secrets and settings are applied, and its serial recorded as applied
(decision 14). A document whose configuration is refused, such as one naming
an unmanaged parameter, is refused whole, `release` with it, as today: a
release installed beside configuration the authority didn't get would be a
state nobody asked for.

### 5.9 Security

What a compromised authority key could do, against what it can do today:

| | Today | With this RFC, on a machine with `sync.allow_release` |
|---|---|---|
| Run code the vendor didn't sign | No | No: only a release a pinned vendor key signed, from the machine's channel |
| Go back to an older release | No | No: never older, no `--allow-older` |
| Pick a superseded release the vendor has moved past | No | No: only the channel's current release, checked again right before installing (decision 16), behind a fresh index (decision 20); a staged release the channel has moved past is refused |
| Install a release that isn't `rollback_safe` at a time of its choosing | No | Only where the machine's operator set `sync.allow_release=ungated` (decision 6); elsewhere the timer's gate holds. Either way the pre-update backup (decision 23) and the rollback run |
| Hold a fleet on the release it runs, past the vendor's fix | No | Only machines with `sync.allow_release` on, for as long as it keeps signing documents that hold; a hold lapses with the document carrying it (decision 21), `doctor` warns while a held machine has a newer release staged, and an operator at the machine can always update |
| Change the channel, the vendor keys, `policy.*`, `sync.*` | No | No: unchanged by RFC 0057 decision 5 |

So the new reach is "when", and "not yet". Both are bounded by the machine's
own switch, which a document can't turn on, and "when" for a release that
isn't `rollback_safe` by a second value of it.

### 5.10 Alternatives considered

- **`update.auto_apply` with a staggered `update.schedule` per kind of
  machine.** Orders a fleet by clock alone, with no feedback: a failed first
  wave doesn't stop the second. It can't cover a release that isn't
  `rollback_safe`, or one that needs a step first.
- **Scripted SSH from the authority's operator.** What dotdash does today,
  with one-time tickets per machine. It works, at a terminal session per
  machine per update, and the authority holds no record of what ran.
- **The authority moving `update.channel` per machine** to a channel per
  release. `update.channel` is local by design (RFC 0057 decision 5), and it
  needs a channel per release.
- **A document naming a bundle, URL or digest.** It makes the authority a
  release source, and a compromised authority key a way to run code the
  vendor never signed. Refused by decision 2.
- **Letting a release's `managed` list include `release`.** The wrong owner:
  whether a machine's release may be moved from elsewhere is its operator's
  decision, and a release can't vouch for how its successors are installed.
- **A command the authority pushes.** RFC 0057 decision 1 (`LOCKED`): pull
  only.

## 6. Tests

- **The document:** `release` with `version`, with `hold`, with both, neither
  or another key (invalid, refused whole).
- **The switch:** off by default; refused without `require_signature` and a
  key; off, a `release` is refused as `not-allowed` and the rest applies, a
  hold included, and the timer installs as it would.
- **Each refusal class:** `older`, `not-offered` (a version the channel
  doesn't offer, one older than staged, and a staged one the channel moved
  past), `index-expired`, `gate`, `no-backup`, `upgrade-from`, `preflight`;
  the machine stays put and the rest of the document applies.
- **Checked again before the install:** a channel that moves on, or an index
  that expires, between the document's apply and the install refuses the
  install; naming the installed release after the channel moved on reports
  `installed`.
- **The gate (decision 6, as ruled):** a release that isn't `rollback_safe`
  is refused as `gate` where the gate applies, and installed where the
  operator lifted it.
- **The install:** stage, then config, then `update --to`; a secret only the
  named release reads, set in the same document, is taken by the update; a
  failed update rolls back and isn't retried under the same serial, and is
  retried under a newer one; naming the installed release changes nothing.
- **Held back:** stopped, drift, an operation waiting, each reported as
  `pending` with its `cause`; installed at the next cycle after.
- **`hold`:** the timer stages and installs nothing, `auto_apply` on; a
  document without it lifts it; an expired one lifts it; an operator's
  `update` still runs and is journalled as under a hold.
- **The row and attestation:** each state and class; the attestation names
  the document; no text leaks.
- **A real update in a suite test:** a document naming the next release of
  `testdata/bundle`, on Docker, through to the new release running.

## 7. Docs

- `pages/docs/reference/desired-state.md`: a "Naming the release" section;
  "What a document can never change" restated: `release.*` and `update.*`
  settings still, the `release` section only with `sync.allow_release`.
- `pages/docs/reference/parameters.md`: `sync.allow_release` and its values.
- `pages/docs/reference/fleet.md`: the `sync.release` block.
- `pages/docs/operating/managing-from-elsewhere.md`: rolling out in waves.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- **Per-group documents** for waves (RFC 0057 §5.12): one document per
  installation already lets the authority group machines however it likes.
- **A rollout engine in morzer:** canaries, percentages, automatic halts.
  They are the authority's, from the rows.
- **Naming a release from another channel.** A machine's channel is its
  operator's (RFC 0057 decision 5).

## 9. Risks

- **An authority that holds by mistake** keeps a fleet off a vendor's fix.
  Mitigated by `doctor`'s warning while a held machine has a newer release
  staged, the hold lapsing with its document, and the operator's own
  `update`.
- **A wave that fails slowly**, healthy at the check and failing an hour
  later, passes the authority's next wave through. Waves are only as good as
  the authority's wait between them; the row gives it what it needs to wait
  on.
- **Two decisions about one machine's release**, the authority's and an
  operator's at the machine, can race. The lock orders them, as it orders
  every operation, and the row reports what ran.

## 10. Unresolved questions

~~Decisions 6 and 12–23, below, each with a recommendation.~~ None. Each was
ruled on 2026-12-02, or is an `ASSUMED` row the build may depart from.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Amends RFC 0057 decision 5 (`LOCKED`) and §5.6.** A document gains a `release` section, naming a version or `hold`, governed by the machine's local `sync.allow_release` rather than the release's `managed` list. The settings decision 5 forbids, `release.*` and `update.*` among them, stay forbidden; desired-state.md's "What a document can never change" is restated to match. Reversing this withdraws document-driven releases from every machine relying on them. |
| 2 | `LOCKED` | **Only a vendor-signed release from the machine's own channel.** Resolved and verified as `update --stage` does: the signature against `policy.signing_keys`, the signed index where pinned, the digest. A document never names a bundle, URL, source or digest. The whole security argument (§5.9) rests on this. |
| 3 | `ASSUMED` | **Never older.** A version older than the installed release is refused as `older`; a document can't pass `--allow-older`. |
| 4 | `ASSUMED` | **Off by default, and local.** `sync.allow_release` is a machine setting no document can change, refused unless `policy.require_signature` is on with a signing key, as `update.auto_apply` is. |
| 5 | `ASSUMED` | **The install is `update --to`, naming the channel.** Stage if needed; then, under the lock and right before installing, the channel's signed index (where pinned) is judged again and the version must still be the one the channel offers, as the timer's install is checked (RFC 0037 decision 3), a check an operator's `update --to` skips. Then the pre-update backup (decision 23), preflight, `upgrade_from`, `min_manager_version`, and the rollback a failed update gets. No new install path. |
| 6 | `ASSUMED` | **Does the unattended gate apply to a document-driven install?** The gate is `rollback_safe` and a readable `database_schema_produces`. The install runs on the sync timer with nobody at the machine, and a release whose migration the previous one can't read leaves the restore after a late failure to nobody. (a) Keep the gate: a document installs only what `auto_apply` would. (b) Keep it unless the machine's operator lifts it locally: `sync.allow_release` takes `off`, `gated` or `ungated`. (c) Skip it, as first drafted: naming the version is the attended decision, made at the authority. Recommended: (b). By default it is as safe as (a). The releases an authority most needs to order are often the ones that aren't `rollback_safe`, and whether one may land with nobody at the machine is for whoever answers for its restore, its operator, set where no document reaches. Whichever is ruled, RFC 0016's gate still governs the timer. Was `OPEN`; ruled by the author 2026-12-02: (b), as recommended. |
| 7 | `ASSUMED` | **Held back as the timer is.** A stopped installation, a configuration file that differs from what the release renders, and an operation waiting for a person hold the install, reported as `pending` with a `cause` of `stopped`, `drift` or `waiting`; it runs at the first cycle after. |
| 8 | `ASSUMED` | **Idempotent.** Naming the installed release changes nothing and reports `installed`, whatever the channel offers now: the one exception to decision 16. |
| 9 | `ASSUMED` | **Tried once per serial.** A named version that failed and rolled back isn't tried again under the same serial; a newer document naming it is a new decision. |
| 10 | `ASSUMED` | **A hold binds the timer and documents, not a person, and only where `sync.allow_release` is on.** Where it is off, a hold is refused as `not-allowed` and binds nothing. An operator's `morzer update` at the machine runs under a hold, and the journal says so. |
| 11 | `ASSUMED` | **Phasing.** One PR after the rulings, for 0.21.0, with docs and changelog. |
| 12 | `ASSUMED` | **Does `hold` stop staging, or only installing?** Recommended: only installing. Staging is RFC 0016's safe middle state, and the row keeps showing the authority what waits. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 13 | `ASSUMED` | **Does the document's configuration reach the named release exactly as pending values do?** Recommended: yes. The cycle stages the named release before applying the configuration, so RFC 0058's sort sees it as staged; names only it manages go pending, and the update takes them. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 14 | `ASSUMED` | **What a refused `release` does to the rest of the document.** Recommended: the rest applies and the serial is recorded as applied; the `release` part is reported refused with its class. A document whose configuration is refused is still refused whole, `release` with it. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 15 | `ASSUMED` | **The update timer and `auto_apply` beside a document's `release`.** Recommended: while the newest applied document names a version or holds, on a machine with `sync.allow_release` on, the timer stages and `auto_apply` installs nothing; without a `release` section, or with one refused as `not-allowed`, the timer is what it is today. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 16 | `ASSUMED` | **Which versions a document can name; in particular one older than a release staged but not installed.** Recommended: only the channel's current release, checked when the document is applied and again right before installing (decision 5). One the channel has moved past is refused as `not-offered`, staged or not, and so is one older than staged. The installed release is the exception (decision 8). The authority chooses when, never which; a channel that moves on mid-rollout moves the waves with it, `upgrade_from` permitting. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 17 | `ASSUMED` | **Rollback by document.** Recommended: never, as the issue proposes; going back stays `morzer rollback` at the machine, a decision made there each time (RFC 0037 decision 4). Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 18 | `ASSUMED` | **The row's fields and the schemas.** Recommended: `sync.release` with `version` or `hold`, `state`, `class` (refused), `cause` (pending) and `at`, sharing fleet row schema 6 and installation schema 26 with #482 and #484, all unreleased in 0.21.0. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 19 | `ASSUMED` | **Attesting a document-driven update.** Recommended: the update's attestation names the document, its serial, digest and authority key id, as `config apply`'s does (`AttestedDesiredState`). Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 20 | `ASSUMED` | **The channel's signed index expired, or naming another release.** Recommended: refuse the named install as `index-expired`, as the timer holds (RFC 0037 decision 3), judged again right before installing (decision 5): an authority can't override the vendor's freshness signal. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 21 | `ASSUMED` | **How long a hold lasts.** Recommended: while the newest applied document carries it and hasn't expired. An authority gone quiet stops holding its fleet when its last document expires, and `doctor` warns while a held machine has a newer release staged. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 22 | `ASSUMED` | **Several machines, and their order.** Recommended: morzer orders nothing across machines; each acts on its own document, and waves are the authority's to sequence from the rows. No group documents, no rollout state in morzer. Was `OPEN`; ruled by the author 2026-12-02: as recommended. |
| 23 | `ASSUMED` | **The pre-update backup on this path.** The machine's `policy.skip_backup_before_update` turns it off for every update. (a) Require it: while that is set, a named release is refused as `no-backup`, as `auto_apply` is (RFC 0016 §5.3). (b) Take it when the machine does, and stop promising it. Recommended: (a). The install runs with nobody at the machine, and the backup is what a late failure is restored from; an operator who skips it for snapshots of their own can still update by hand. Was `OPEN`; ruled by the author 2026-12-02: (a), as recommended. |
| 24 | `ASSUMED` | **Consent to contact the vendor's registry.** `sync.allow_release` other than `off` also needs `update.channel` set and `update.check` on, as it needs the signature requirement with a key (decision 4's `policy.require_signature`: the key `config set` takes and names is `release.require_signature`, and `Validate` names its field in state, `policy.require_signature`), since staging the named release peeks the channel, a phone-home `update.check` gates (RFC 0016). Turning any of them off while it is on is refused, at `config set` and in `Validate`. The authority's document never stands in for the operator's consent. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, consent to contact the registry); accepted by the author 2026-12-02. |
| 25 | `ASSUMED` | **Where the authority writes `release`.** In the file `state publish` takes, read as a desired-state body; no new flag. A local change document, `config apply -f`, refuses it. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, where `release` is written); accepted by the author 2026-12-02. |
| 26 | `ASSUMED` | **`hold: false`.** Invalid, refused whole: a document without `release` is what lifts a hold (decision 21). Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, `hold: false`); accepted by the author 2026-12-02. |
| 27 | `ASSUMED` | **Checked again right before installing.** The install cycle's own `FollowChannel` peek is what the channel offers now; under the update's lock the install is refused when the staged candidate is no longer the named version from the channel followed now, and the index is judged as for the timer's install. No second peek under the lock, so a channel that moves between the cycle's peek and the lock is not caught by that install, and is by the next cycle's peek. Narrows decision 5, which reads as a second look at the channel under the lock. Ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, the check before installing; decision 5, 2026-12-02T17:20:37Z, attempt 2, which records it as departing from decision 5); accepted by the author 2026-12-02. |
| 28 | `ASSUMED` | **Retries and lapse.** Every sync tick retries a `pending` release while its document is in force, a tick the hint skipped included. Past the document's expiry nothing is installed and the authority owns nothing, for a named version as for a hold (decision 21), so a quiet authority hands the machine back to its timer; `doctor` says the release lapsed. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, retries and lapse); accepted by the author 2026-12-02. |
| 29 | `ASSUMED` | **The refusal classes.** `gate` is `AssessUnattended`'s recovery half, relaxed on a dev installation as for the timer; `no-backup` is `policy.skip_backup_before_update` whichever value of `sync.allow_release`; `upgrade-from` is `CheckUpgrade`'s problems, `upgrade_from` and `min_manager_version`; `preflight` is a value the release needs and lacks, or `update`'s other refusals before the engine runs; `failed` is a run that ended unsucceeded. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, the refusal classes); accepted by the author 2026-12-02. |
| 30 | `ASSUMED` | **The order of the checks.** `not-allowed`; `installed` or `older`; `no-backup`; staged, or `pending`, `unreachable`, when staging failed for a reason the next attempt need not repeat, a registry that did not answer or answered with a server error, a cancelled download, or a full, read-only or failing disk (#503); `index-expired` for a staging refusal the channel's index made; `not-offered`; `index-expired` for an index that expired or names another release; the configuration; then `pending` (`stopped`, `waiting`, `drift`); `gate`; `upgrade-from`; `preflight`; the update. The order decides the class a release failing two of them reports. Ruled by the author 2026-12-02 with `not-offered` before `index-expired`, and built with a staging refusal the index made reported first, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, the order of the checks; unlisted, 2026-12-02T17:20:37Z, drift, the order as built); accepted by the author 2026-12-02. |
| 31 | `ASSUMED` | **A failed install and the timer's candidate.** A document's failed install is recorded on `sync.release`, never on the update candidate, so the serial is the retry key (decision 9). Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, the timer's candidate); accepted by the author 2026-12-02. |
| 32 | `ASSUMED` | **`sync now --dry-run`.** Stages and installs nothing and records nothing; it reports what it can decide without fetching, `not-allowed`, `installed`, `older` and `no-backup`, a hold as `held`, and otherwise that the release would be staged and installed, its document's values judged against the release staged now (decision 37). Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, a dry run); accepted by the author 2026-12-02. |
| 33 | `ASSUMED` | **An operator's `update` while the authority names a version.** Journalled as under a hold (decision 10): `authority_release` records what the document said, `hold` or the version. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, an operator's update); accepted by the author 2026-12-02. |
| 34 | `ASSUMED` | **Held back by an unreachable registry.** A registry the staging cannot reach holds the release `pending` with a fourth cause, `unreachable`, retried as the rest are; a bundle that fails its signature or digest is `not-offered`. Supersedes decision 7's list of causes. Departed from decision 7 in execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (decision 7, 2026-12-02T12:01:38Z); accepted by the author 2026-12-02. |
| 35 | `ASSUMED` | **When the outcome is written.** The verdict before the install, refused with its class, held, installed or accepted, commits with the serial in `config apply`'s record step; the install's outcome is a second write, under the deployment lock. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, when the outcome is written); accepted by the author 2026-12-02. |
| 36 | `ASSUMED` | **An older manager.** A manager before 0.21.0 refuses a document carrying `release` whole, as `invalid`, by the parser it has; no negotiation. The authority names a release only to machines whose row shows 0.21.0 or later. Added by execution and ruled by the author 2026-12-02, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:01:38Z, an older manager); accepted by the author 2026-12-02. |
| 37 | `ASSUMED` | **A dry run against an unstaged release.** A dry run stages nothing, so it sorts a document's values against what is staged now: a value only an unstaged named release reads plans as `unmanageable`, though the real cycle stages first and applies it. Found in execution, see logs/rfc-0068-release.md (unlisted, 2026-12-02T12:17:08Z, discovery, a dry run); accepted by the author 2026-12-02. |

## 12. Phasing

One phase, one PR, now that decisions 6 and 12–23 are ruled: the document
section, the setting, the cycle's install, the state and row fields, the docs.
For 0.21.0.
