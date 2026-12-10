# RFC 0076 — A cryptographic policy per purpose, and the order post-quantum changes land in

- **Status:** 📝 Draft — design ruled; P1 and P2 shipped, and the rest is
  0077's and 0078's. Proposed 2026-12-05 and ruled by the author the same
  day: rows 6, 8, 9, 11, 12 and 14, each its lean. P1 shipped in #632. Rows
  16–26 record what its build added, from
  [logs/rfc-0076.md](../logs/rfc-0076.md), accepted by the author in #634.
  P2, the section, shipped in #655 with 0077 P3, its first writer. Rows
  27–29 record what that build added, from
  [logs/rfc-0077.md](../logs/rfc-0077.md), accepted by the author in #684.
  Rows 1–4 are `LOCKED` because RFCs 0077 and 0078 are written on top of
  them.
- **Scope:** What RFCs [0077](0077-secret-state-and-recovery-keys-on-hybrid-post-quantum-age-recipients.md)
  (encryption) and [0078](0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations.md)
  (signatures) share, so that neither decides it alone and the two do not
  decide it differently: the threat both answer, as it applies to morzer; the
  invariants every post-quantum change keeps; **one `crypto` section in the
  installation state**, holding a mode and a monotonic floor *per purpose*
  rather than one global switch, and the rules `update`, `rollback`,
  `self-update`, `installation import` and `restore` follow so none of them
  lowers it; a report of what each purpose is configured to do against what
  was actually found and verified; and the order the changes land in across
  morzer releases, readers before writers. **Contract changes:** an
  installation schema bump when the section first appears (built by whichever
  of 0077 or 0078 lands its first writer); no manifest change of its own.
  **Out of scope:** any algorithm, key format or wire format (0077, 0078);
  TLS, which is Go's (§3.4); FIPS 140 validation, which is a separate
  deliverable this program does not imply; and every other repository, which
  appears here only as a coordination dependency.
- **Related:** [`internal/domain/installation.go`](../internal/domain/installation.go)
  (`InstallationSchemaVersion`, `Validate`);
  [`internal/domain/fleet.go`](../internal/domain/fleet.go)
  (`FleetSchemaVersion`); [`internal/domain/export.go`](../internal/domain/export.go)
  (`InstallationExport`, `isSupportedAPIVersion`);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`sopsToolCheck`); [`internal/infra/agecrypt/agecrypt.go`](../internal/infra/agecrypt/agecrypt.go);
  [`internal/adapters/secrets/sopsage/`](../internal/adapters/secrets/sopsage/);
  [`internal/adapters/verify/`](../internal/adapters/verify/);
  [`internal/adapters/managerfeed/signed/signed.go`](../internal/adapters/managerfeed/signed/signed.go);
  [0003](0003-secrets-recovery-and-onboarding.md) (SOPS and age chosen);
  [0004](0004-distribution-and-verification.md) (minisign chosen, decision 7);
  [0017](0017-recovery-artifacts.md) (the export in a backup);
  [0026](0026-fleet-as-a-read-model.md) (fleet rows, readers first);
  [0028](0028-the-machines-signing-identity.md) (the machine's key);
  [0037](0037-freshness-of-a-signed-release.md) (version floors, the channel
  index); [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
  (an age recipient in the fleet row). NIST [FIPS 203](https://csrc.nist.gov/pubs/fips/203/final),
  [204](https://csrc.nist.gov/pubs/fips/204/final), [205](https://csrc.nist.gov/pubs/fips/205/final)
  and [IR 8547](https://csrc.nist.gov/pubs/ir/8547/final).
- **Origin:** the Morze cryptographic resilience program's proposals of
  2026-12-04: a shared security model and two morzer proposals (M1,
  encryption and recovery; M2, release, update and attestation trust). This
  RFC carries the shared model's decisions that bind morzer; 0077 and 0078
  carry M1 and M2. Every source reference in them was checked against this
  checkout (§3), and the places they did not hold are listed in each RFC.

---

## 1. Summary

morzer protects two things with public-key cryptography today: secrets, with
age X25519 recipients (inside SOPS, and on every archive that leaves a machine),
and authenticity, with minisign Ed25519 signatures (releases, the manager's own
releases, attestations, fleet rows, support bundles, desired state). Both are
broken by a cryptographically relevant quantum computer, and in different ways:
a recorded ciphertext can be opened later, so encryption has to move **before**
one exists; a signature can only be forged **once** one exists, so trust has to
move in time and be bootstrapped from something the attacker does not control.

This RFC fixes what the two migrations share. Policy is per purpose, each
purpose has one owner, and none of them is a global "post-quantum" flag. The
installation records, per purpose, a mode and a floor that only an explicit,
journaled operation raises, and no update, rollback, import or restore lowers.
`doctor` says what is configured, what was found and what was verified, and
treats unknown as not passing. Every change ships its reader in one release and
its writer in a later one, so an older manager or an older authority never
meets an artifact it cannot read, and no strict mode is entered without a
recovery proof on that installation.

## 2. Motivation

**The data at risk from recording is already off the machine.** Backups are
age-encrypted and pushed to targets (RFC 0009) that a third party operates;
desired-state documents are age-encrypted to a machine and published to a
bucket or a git repository (RFC 0057, RFC 0069); facts go the same way; an
installation export carries the SOPS document byte for byte (`export.go:74-87`).
Every one of those is a ciphertext whose file key is wrapped to an X25519
recipient, sitting where someone other than the operator can copy it today and
open it once a quantum computer exists. The secret values inside — database
passwords, API tokens — often outlive the hardware they were generated on.

**The signatures protect future operations.** An Ed25519 release signature,
manager-release signature or machine signature cannot be forged today. It can
be forged by whoever first has a quantum computer, and from then on an
`update`, a `self-update` or a fleet reader accepts what that party signs.
What has to exist before then is a second, post-quantum trust root that
machines learned through a channel the attacker could not already forge.

**Two RFCs would otherwise decide the same things twice.** M1 and M2 each
propose a "security epoch independent of app version", each propose `doctor`
output, and each need an installation schema bump and a rule for what
`installation import` does with an older record. Decided separately they would
produce two epoch fields with two meanings, and an operator would read two
vocabularies for one question.

The program's threat model cites a statement by the cryptographic research
community (CIRG), a Reuters report and an NCSC statement on research published
2026-11-30, as material to timing but not a practical break of standardised
ML-KEM or ML-DSA; those sources were not read for this RFC and nothing here
depends on them. NIST IR 8547 is final (document history: "10/27/26: IR 8547
(Final)", read 2026-12-05); its transition milestones were not on the page read
and are not restated.

## 3. Current state

### 3.1 What is protected, by what, and who owns the choice

| Purpose | Today | Who chooses the key | Code |
| --- | --- | --- | --- |
| Secret state | SOPS, run as an external binary, with age X25519 recipients; three recipient kinds: `machine`, `recovery`, `operator` | the operator, per installation | `sopsage/sopsage.go:313-352`, `ports/secrets.go:178-188` |
| Backups | every component age-encrypted except `backup.json`; the export component to recovery keys alone | follows the secret state's recipients | `hookbackup/backup.go:403-431`, `:603-616` |
| Support bundle | age, to recipients the vendor's manifest declares; plaintext when it declares none | the vendor | `ops/support.go:672-692`, `domain/support_recipients.go:47` |
| Desired state, facts | age, to the machine's recipient in its fleet row, and to `sync.recipient` | the authority, the machine | `ops/state.go:199-218`, `ops/facts.go:344`, `ops/settings.go:591-596` |
| Vendor releases, channel index | minisign Ed25519 over `SHA256SUMS`, keys the installation trusts | the vendor | RFC 0004 §5.5, RFC 0037, RFC 0052 |
| Manager releases | minisign, key embedded in the binary | the morzer project | `managerfeed/signed/signed.go`, RFC 0046 |
| Machine statements | minisign Ed25519, one key per installation: attestations, fleet rows, facts, support bundles | the machine | RFC 0028 |
| Desired state | minisign Ed25519, the authority's key; a machine pins one (`sync.authority`) | the authority | RFC 0057, `domain/sync.go:35-36` |
| Transport | Go's `crypto/tls` | Go | §3.4 |

Every age recipient morzer itself parses goes through `age.ParseX25519Recipient`
(`agecrypt.go:142-149`, `sopsage/recipients.go:460-470`); every key morzer
generates comes from `age.GenerateX25519Identity` (`recipients.go:434-454`,
`generate.go:47-52`). Signatures go through `jedisct1/go-minisign`, which knows
only Ed25519 (its `Verify` refuses any public key whose algorithm is not `Ed`).

### 3.2 Versioned contracts and the readers-first rule

The installation state carries `InstallationSchemaVersion = 27`
(`installation.go:147`), and a manager refuses state written by a newer one
(`installation.go:1287-1293`: "installation was written by a newer manager …
upgrade the manager; state migrations only run forward"). The export has an
`api_version` an older manager refuses (`export.go:129-134`). Fleet rows carry
`FleetSchemaVersion = 7` (`fleet.go:44`), and the comment above it states the
rule this RFC generalises: a new field goes out in a schema bump "so a schema 2
reader refuses a row from a manager that has them, as it should: **the
authority reading the fleet is upgraded first**" (`fleet.go:34-36`). The
roster is `FleetRosterSchemaVersion = 1` (`fleet_roster.go:39`).

### 3.3 Floors that exist

RFC 0037 gives version floors per installation and per channel, and a signed
channel index with a sequence and an expiry. They are **release-version**
floors: a rollback with `--allow-older` lowers what the installation runs on
purpose. Nothing records a floor on *cryptography*: no field says "this
installation's secret state is hybrid and may not be written classically
again", or "this installation requires a post-quantum release signature".

### 3.4 Transport

morzer sets no `CurvePreferences` on any `tls.Config` it builds
(`dnshint.go:167`, `proxydial.go:130`, `gitrepo/remote.go:109`,
`s3/proxy.go:64`), so its TLS clients offer Go's default key-exchange groups.
On the Go 1.27.4 toolchain read here that default list begins with
`X25519MLKEM768` (`crypto/tls/defaults.go:40`); release builds use the
toolchain the `go` directive names (`release.yaml:61`, `go-version-file:
go.mod`), which is 1.26.0 (`go.mod:3`), and that toolchain's default was not
read for this RFC. Whether the far end negotiates a hybrid group is the
server's choice and is not recorded anywhere.

### 3.5 What `doctor` says today

`sopsToolCheck` accepts `sops` "at any version: the secret state is written
with it, and morzer asks for no minimum" (`doctor.go:1676-1680`). No check
names a key type, and nothing reports which recipients or signatures are
classical.

## 4. Goals / Non-goals

**Goals**

- One vocabulary for "what protects this, and what is required", shared by
  0077 and 0078, `doctor`, the fleet row and the docs.
- A floor that no routine operation lowers, recorded where the existing
  compatibility machinery already makes an older manager refuse it.
- An order of releases in which no machine, authority or vendor tool meets an
  artifact it cannot read.

**Non-goals**

- **A global "post-quantum" setting or score.** Each purpose has a different
  owner and different readers (§3.1); one switch would either wait for the
  slowest of them or claim what is not true of some.
- **A crypto service or shared library across repositories.** morzer stays a
  Go binary that calls age, SOPS and Go's `crypto` packages; what is shared
  with other repositories is suite names and, if wanted, an evidence schema
  version (row 14).
- **Saying anything is "quantum-safe".** Docs and output name the suite and
  what was verified, never a badge.

## 5. Design

### 5.1 Invariants

Every change under 0077 and 0078 keeps these. They are the source proposals'
common invariants, kept where they bind code in this repository:

1. **Purpose-specific.** Encryption to a recipient, release signatures,
   machine signatures, manager signatures and transport are separate
   capabilities with separate keys. A signing key is never an encryption key
   (RFC 0028's scope already says "not a second encryption identity").
2. **Algorithm from trusted policy and the parsed key, never from a header
   alone.** A suite is derived by parsing the key or the stanza with the
   upstream parser. A sidecar, a manifest field or a trusted comment may
   *display* a suite; it never selects one. Unknown identifiers and
   unsupported combinations are refused. A suite name stands for immutable
   wire semantics: a new construction gets a new name, never a new meaning
   for an old one.
3. **No weaker retry.** A verification or decryption that fails is never
   retried with a weaker algorithm or a different key set. Unknown format is
   not plaintext. The codebase already behaves this way in each place it
   could fall back: an empty recipient list is refused rather than written in
   the clear (`agecrypt.go:48-51`), a declared but unusable support
   recipient is a refusal (RFC 0024 decision 3a, `LOCKED`), and an
   unencrypted export inside a backup is refused (`recovery_backup.go:328-341`).
4. **Readers before writers** (row 2).
5. **Configured, found, verified are different words.** `unknown` is not
   `pass`, and a strict mode refuses unknown evidence on a path it requires.
6. **Recovery before enforcement** (row 4).
7. **Re-encryption does not undo capture; re-signing does not rehabilitate.**
   A ciphertext copied before a switch stays as weak as it was; docs say so,
   and 0077 tells the operator which secrets to rotate. A statement signed by
   a key later found compromised is re-issued only from an independent
   record, never by re-signing what that key signed.
8. **No secret material in output.** Inventories, logs, the journal, fleet
   rows and attestations carry key kinds, counts and public fingerprints,
   never an identity.

### 5.2 Purposes, owners and modes

A **purpose** is a row of §3.1. Each has exactly one owner, and only that owner
raises its floor:

| Purpose | Owner | Modes (illustrative names, row 6) |
| --- | --- | --- |
| `secrets` — the SOPS state and everything encrypted to its recipients (backups, export) | operator | `compatible` → `hybrid` → (`legacy` restore only, never active) |
| `release` — vendor release and channel-index signatures | vendor, through signed policy | `compatible` → `required` |
| `manager` — manager release signatures | morzer project, compiled in | `compatible` → `required` |
| `machine` — this installation's own statements | operator | `compatible` → `dual` → `required` |
| `authority` — desired-state documents a machine applies | the authority, pinned by the machine's operator | `compatible` → `required` |

Archives encrypted to *someone else's* recipients — a support bundle to the
vendor, desired state to a machine, facts to an authority — follow the
recipient's kind: morzer parses what it is given and refuses mixtures (0077),
but the floor is the recipient owner's, not this installation's.

### 5.3 One `crypto` section in the installation state

```yaml
# installation.yaml, illustrative; fields are owned by 0077 and 0078
crypto:
  secrets:
    mode: hybrid
    since: 2027-02-01T10:00:00Z
    recovery_proved: 2027-02-01T09:40:00Z   # 0077 §5.5, step 3
  release:
    policy_epoch: 3      # highest signed vendor policy accepted, 0078 §5.5
  machine:
    mode: dual
```

Rules, whoever adds the first field:

- **The first writer bumps `InstallationSchemaVersion`**, so an older manager
  refuses the state (`installation.go:1289`) instead of reading past the
  section and writing classically. That refusal is the mechanism for "an
  older manager may not run after the cutover"; nothing else is needed for an
  installation's own operations.
- **A floor is raised only by a named, journaled operation** with a
  `--dry-run` plan (0077's migration, 0078's trust activation), never as a
  side effect of `update` or `apply`.
- **Nothing routine lowers a floor.** `update`, `rollback --allow-older`,
  `self-update` and `restore` carry the section through unchanged; RFC 0037's
  version floors keep their own meaning, and a rollback to an older release
  is allowed only if that release meets the current floors.
- **Import carries the floor.** The export gains the section (an `api_version`
  bump, refused by older managers, `export.go:129-134`), and import writes it
  as found. An export with a *lower* floor than the installation it replaces
  is refused unless the operator names the lowering (row 8).
- **Lowering is break-glass:** one explicit operation, never an environment
  variable or a flag on a routine command, that journals itself, emits an
  attestation and shows in the fleet row.

### 5.4 What `doctor` and a status report say

Per purpose, three columns, and a fourth for the one fact that gates
enforcement:

| Column | Example (secrets) | Source |
| --- | --- | --- |
| configured | `compatible` | the `crypto` section |
| found | 3 recipients: 1 machine, 1 recovery, 1 operator, all `age-x25519` | parsed from the SOPS header (`recipients.go:79-126`), never the sidecar alone |
| verified | sops 3.13.3 round-tripped a hybrid fixture | a probe, not `--version` |
| recovery proved | never / 2027-02-01 | the `crypto` section |

`unknown` is reported as a problem on any purpose whose mode requires it. The
fleet row carries the configured mode and the found suites per purpose, so an
authority sees a fleet's migration without logging in (a fleet schema bump,
row 10). Nothing in any of it is secret.

### 5.5 The order releases land in

The program's gates G0–G6, as morzer releases. Each step names the RFC phase
that builds it, and starts only once the gates it depends on have shipped in a
release. The two RFCs are separate chains through the table: 0077's later
phases depend on G2 and on 0077's own earlier phases, never on G3, which is
0078's alone (row 15); 0078 P3 depends on G3:

| Gate | In morzer | Built by |
| --- | --- | --- |
| G0 baseline | the §5.4 report, read-only, in `doctor` | this RFC, P1 |
| G2 readers | parse and decrypt hybrid age everywhere morzer reads; verify ML-DSA where present; refuse mixtures; sops floor checked | 0077 P1, 0078 P1 |
| G3 trust bootstrap | a post-quantum manager root provisioned out of band; vendor tooling able to publish dual signatures | 0078 P2 |
| G4 new writes | hybrid keys for new installations (opt-in, then default); the migration operation; dual signatures published | 0077 P2–P4, 0078 P3 |
| G5 enforcement | strict modes, opt-in per installation, never flipped by an update | 0077 P3 (the migration's commit is the floor for that installation), 0078 P4 |
| G6 retirement | legacy only as an explicit, isolated restore path | 0077 P5, 0078 P5 |

G1 (runtime images) belongs to another repository and gates nothing here:
morzer distributes images, it does not build them.

### 5.6 Coordination outside this repository

Named so they are not mistaken for work here: **platform-images** builds
capable images and can do so without morzer; **Forze** tests its own runtime's
algorithms without morzer; **vendor bundle tooling** (the CI that signs a
vendor's bundle) must publish 0078's dual signatures before a vendor raises its
release floor; **authorities** that read fleet rows and publish desired state
upgrade to 0077 P1 before any machine they manage writes a hybrid recipient
into its row. morzer shares suite names and nothing at runtime.

### 5.7 Alternatives considered

- **One global profile** (`COMPATIBLE`, `PQ_STANDARD`, `PQ_HIGH`,
  `PQ_DIVERSE`, as the shared model proposes). It reads well and is wrong for
  morzer: the vendor, the operator and the morzer project each own a purpose,
  and a profile flipped by one cannot honestly describe another's. The
  profiles survive as a docs table mapping to per-purpose modes.
- **One security epoch for everything.** Both source proposals say "an epoch
  independent of app version", and they mean two things: M1's is a mode the
  operator chose; M2's is the highest *vendor-signed* policy accepted. One
  number would let a vendor's policy bump read as the operator's migration,
  or the reverse.
- **No shared RFC; each of 0077 and 0078 decides its own.** Viable, and
  cheaper by one document. It loses on the schema bump, the import rule and
  the `doctor` vocabulary, each of which would then be decided twice, by
  whichever RFC landed first, without the other in view.

## 6. Tests

- A state with the `crypto` section is refused by the previous release's
  manager (the existing newer-schema refusal, asserted with a fixture).
- `update`, `rollback --allow-older`, `restore` and `self-update` leave every
  floor unchanged; a rollback to a release below the `release` floor is
  refused.
- Import: an export with a lower floor is refused without the named
  lowering; with it, the lowering is journaled and attested.
- `doctor` on a state whose found suites contradict its mode reports it; an
  `unknown` on a required path is a failure, not a pass.
- No identity, private key or secret value appears in the report, the fleet
  row or the journal (the existing leak scans, extended to the new fields).

## 7. Docs

An explanation page, "Post-quantum cryptography in morzer": what each purpose
uses, what moves first and why (recording now versus forgery later), what a
re-encryption does not undo, and what morzer does not claim (FIPS validation,
endpoint compromise, "quantum-safe"). The `doctor` reference gains the report.
The security model page's known gaps gain one line per purpose until its
strict mode exists.

## 8. Out of scope

- **TLS policy.** Go's default groups already include a hybrid ML-KEM group
  on the toolchain read (§3.4); pinning or reporting negotiated groups is a
  separate design, opened if an operator needs proof of what was negotiated.
- **FIPS 140 validation.** Go's `crypto/mldsa` is unavailable under the Go
  FIPS module v1.0.0 (its package doc says so); a validated build is its own
  deliverable.
- **A second post-quantum KEM family.** HQC is selected by NIST but has no
  standard age recipient; age's hybrid recipient is the only post-quantum
  KEM morzer can use without a format of its own (0077).

## 9. Risks

- **Read as security theatre.** A `hybrid` mode on secrets whose old
  ciphertext sits in last year's backups protects new captures only. Every
  surface that shows the mode also says what it does not undo.
- **The floor as a trap.** A floor nobody can lower can strand an
  installation whose new key is lost. That is why row 4 refuses enforcement
  before a recovery proof, and why break-glass exists and is loud.
- **Two releases per change slows everything.** Accepted: the alternative is
  a release whose new artifacts an older authority refuses in production,
  which the fleet rule (§3.2) exists to prevent.

## 10. Unresolved questions

- ~~The rows marked `OPEN` below, each with a lean.~~ None: each was ruled
  on 2026-12-05 as leaned, and is an `ASSUMED` row the build may depart from.
- Go 1.26's default TLS groups, which this RFC did not read (§3.4): settled
  by reading `crypto/tls/defaults.go` at 1.26.0, if row 13 goes beyond
  "Go's default".

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Policy is per purpose, each purpose has one owner, and there is no global post-quantum switch or level** (§5.2). The owners differ (operator, vendor, morzer project, machine) and so do the readers, so a single flag would either wait on the slowest or describe one owner's choice as another's. 0077 and 0078 are each written against one purpose; merging them later means re-deciding both. |
| 2 | `LOCKED` | **Readers ship before writers, in an earlier release.** A manager, an authority or a vendor tool that may receive a new-form artifact (a hybrid recipient, a hybrid stanza, an ML-DSA signature, a new section in state, an export or a row) can read it, or refuses it by version, before any writer emits it. This is the fleet rule (`fleet.go:34-36`) applied to every artifact. Consequence: every change is at least two releases, and a writer that lands with its reader is a defect. |
| 3 | `LOCKED` | **No weaker retry, no silent downgrade, unknown is not plaintext or pass** (§5.1, 3 and 5). A failed decryption or verification is never retried under a weaker suite; a strict mode refuses unknown evidence. The codebase already refuses each fallback it could take (§5.1); new code inherits the rule rather than re-arguing it. |
| 4 | `LOCKED` | **No strict mode without a recovery proof on that installation.** Entering a strict secrets mode needs proof, recorded, that the operator holds each new offline recovery identity (0077 row 5); entering a strict trust mode needs a root provisioned out of band (0078). RFC 0003's contract is that the offline key rebuilds a machine, and a cutover that strands it breaks that contract for good. |
| 5 | `ASSUMED` | **One `crypto` section in `installation.yaml`, added with a schema bump by its first writer** (§5.3). The bump is what makes an older manager refuse; a separate file would need its own refusal. |
| 6 | `ASSUMED` | **Mode names, and whether profiles exist at all.** **Lean:** per-purpose modes with plain names (`compatible`, `hybrid`, `required`, `dual`), and the shared model's profiles only as a docs table mapping each to modes. A profile setting would need a precedence rule against per-purpose modes, and morzer has four purposes, not forty. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 7 | `ASSUMED` | **Floors are raised only by a named, journaled, dry-runnable operation, and lowered only by break-glass** (§5.3). Matches the engine's plan, journal and verify steps; a floor changed as a side effect of `update` could not be planned. *(Refined by decision 27.)* |
| 8 | `ASSUMED` | **Import of an export whose floor is lower than the installation it replaces.** **Lean:** refused unless the operator names the lowering on the command, which journals and attests it. On a fresh machine there is nothing local to compare with, so import writes the export's floor as found, and the fleet row makes a lowered floor visible to an authority. An independent anchor for a fresh machine (the newest backup's manifest on the target) is a later refinement, not v1. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 27.)* |
| 9 | `ASSUMED` | **The default change** (shared model §7, first decision). **Lean:** readers in release N; hybrid opt-in for new installations in N+1; the default for new installations flips in a later minor, once the sops floor (0077) has been enforced for a release; strict modes stay opt-in per installation and are never flipped by an update. Each step is a deliberate release decision recorded in the CHANGELOG. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 10 | `ASSUMED` | **The fleet row reports mode and found suites per purpose**, in a fleet schema bump under the readers-first rule. An authority managing a fleet needs the migration's progress without a login per machine (RFC 0026's reason for rows). |
| 11 | `ASSUMED` | **Retention and regulatory requirements, and FIPS** (shared model §7, second). **Lean:** per deployment and outside morzer; morzer records only which legacy keys an installation still holds for old backups and until when, and docs state that implementing a FIPS algorithm is not a validated-module claim. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 29.)* |
| 12 | `ASSUMED` | **Who owns cutover, exception expiry and break-glass** (shared model §7, fifth). **Lean:** the operator owns `secrets` and `machine`, the vendor `release` (through signed policy), the morzer maintainers `manager`. An exception carries an expiry date in the `crypto` section, and `doctor` warns once it passes. Break-glass is a command, journaled and attested, never an environment variable. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 13 | `ASSUMED` | **TLS stays Go's default** (§3.4, §8). morzer sets no curve preferences and adds none; a hybrid group is offered wherever the toolchain's default includes one. |
| 14 | `ASSUMED` | **Cross-repository sharing and private formats** (shared model §7, fourth). **Lean:** share suite names only (`age-x25519`, `age-mlkem768x25519`, `minisign-ed25519`, `mldsa65`, `mldsa87`, `slhdsa-sha2-256s`), and an evidence schema version if platform-images or Forze asks for one. No private encryption format (age and SOPS stay); a signature bundle only as thin as 0078 needs, and the morzer binary is its reference reader unless a vendor needs another language. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 15 | `ASSUMED` | **Encryption moves first.** Recording today is the threat to secrets; forgery needs a quantum computer at the time of the attack. 0077 P1 and 0078 P1 can ship in one release, but 0077's migration is not held for 0078's trust bootstrap. |
| 16 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entry at 2026-12-07T12:31:00Z)* **P1 is five non-fatal `doctor` checks, one per purpose, with §5.4's columns in each message.** They are `crypto.secrets`, `crypto.release`, `crypto.manager`, `crypto.machine` and `crypto.authority`, in a `crypto` category (`doctor_crypto.go:31-63`, `preflight.go:166-168`). A check's result holds an id, a category, a status, a message and a remedy, and no structured field (`events/event.go:216-225`), so each message reads `configured …; found …; verified …`, and `crypto.secrets` adds `; recovery proved …` (`doctor_crypto.go:66-68`). `doctor --json` is a monitoring contract (`doctor.go:28-29`): it gains these five results and no field, and the scheduled run's metrics gain a series for each id (`metrics.go:305-317`). The checks read local state alone, with no fetch, no write and no probe of their own. So none is in `offMachine`, and the console's doctor runs all five, under the test that fails on any write (`doctor.go:81-90`, `console_reads_test.go:250-258`). Without an installation none runs (`doctor.go:220-234`). |
| 17 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entries at 2026-12-07T12:31:10Z and 12:33:00Z)* **A recipient's suite is `agecrypt.ParseRecipient`'s.** The report takes the suite of each key in the SOPS header from the function RFC 0077 P1 added for its §5.1. It names whichever of age's parsers accepted the key, `age-x25519` or `age-mlkem768x25519`, in decision 14's words (`agecrypt.go:185-219`), and P1 adds nothing to agecrypt. A suite is never inferred from a key's shape, only from the parser that accepts it, and a key neither parser accepts is counted `unknown` (`doctor_crypto.go:84-88`). |
| 18 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entries at 2026-12-07T12:31:20Z and 12:33:10Z)* **A signature key's suite and id are `domain.ParsePublicKey`'s.** The plan read a key through `MinisignKeyID`, which names a minisign key and nothing else (`domain/sync.go:733-739`). RFC 0078 P1 made typed keys real, and `policy.signing_keys` may now hold `mldsa65` and `mldsa87` keys, which `MinisignKeyID` would leave unnamed. So `found`, for every purpose but secrets, lists each key by the suite and id `ParsePublicKey` gives, a minisign key's id as minisign prints it (`doctor_crypto.go:184-196`, `domain/signature.go:61-95`, `:107-119`), as RFC 0078 decision 31 has the report read keys. A key the parser refuses is counted `unknown`, never guessed, and that includes an `slhdsa-sha2-256s` key, which has no verifier in this manager (`domain/signature.go:76-81`). |
| 19 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entries at 2026-12-07T12:31:30Z and 12:32:20Z)* **Until the `crypto` section exists, the columns it will hold read their defaults.** The installation state holds no crypto field, so every purpose is in its lowest mode by construction. `configured` reads `compatible (no crypto section)`, or `compatible (compiled in)` for `manager`, whose mode the binary carries (`doctor_crypto.go:27`, `:50`). `compatible` requires nothing, so `unknown` in a later column is no problem (§5.4). Only `crypto.secrets` carries `recovery proved`, the one purpose §5.4's example gives it, and it reads `not recorded` until 0077 P3 records a proof (`doctor_crypto.go:35`). |
| 20 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entry at 2026-12-07T12:31:40Z)* **What each purpose's `found` and `verified` columns read.** `found` is, for secrets, the secret store's `Recipients` (decision 22); for release, `policy.signing_keys`; for manager, the keys a self-update is verified against (decision 21); for machine, `signing.public_key` in state, never the key file; and for authority, `sync.authority` (`doctor_crypto.go:33-57`). Secrets' `verified` is decision 25, and release's decision 26. Authority's is the applied document when its key id is the pinned key's, the rule by which an applied document counts (`doctor_crypto.go:170-180`, `domain/sync.go:177`). Manager's and machine's read `unknown`, since nothing records a check against those keys. Each column names counts, kinds, suites and key ids, never a whole key and never an identity (`crypto_report_test.go:80-83`). |
| 21 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entries at 2026-12-07T12:31:50Z and 12:33:30Z)* **The manager's keys come from the unpacker, through `ManagerUnpacker.Keys()`.** The lifecycle layer may not import an adapter (`.golangci.yml:48-60`), so the plan carried the key in a `Deps.ManagerKey` set in `internal/cli` from `signed.ReleaseKey()`. That function returns the whole `morzer.pub`, a comment line and the key, which `ParsePublicKey` refuses as more than one line (`signed/signed.go:38-41`, `signed/morzer.pub:1-2`, `domain/signature.go:66-70`). And RFC 0078 P1 gave the unpacker the ML-DSA roots a release's set is checked against, none until P2. So `ports.ManagerUnpacker` gains `Keys()`, the keys a manager release is verified against as text `ParsePublicKey` reads: the embedded minisign key's line, then any ML-DSA root (`ports/manager.go:58-61`, `signed/signed.go:78-85`). `crypto.manager` reports them, and a build with no unpacker names none (`doctor_crypto.go:45-51`). No `Deps` field and no wiring in `root.go` is added. |
| 22 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entry at 2026-12-07T12:32:00Z)* **Secrets' `found` counts the header's keys and their suites, with the kinds `Recipients` gives.** §5.4 has `found` parsed from the SOPS header, "never the sidecar alone", and its own example counts recovery and operator keys, a fact the header does not hold. `Recipients` reads each key from the header, marks the machine's by comparison with the machine identity when the identity file can be read, and takes every other kind from the sidecar, a key the sidecar does not name being `operator` (`sopsage/recipients.go:78-117`). When the identity cannot be read, the machine's key takes the sidecar's kind like any other (`recipients.go:97`), so a machine key counted `operator` does not show that the machine has lost access. So the count and each suite are the header's keys, parsed (decision 17), and the kinds are the sidecar's but for the machine's (`doctor_crypto.go:72-97`). A header that cannot be read makes the column `unknown`, naming why, and a state with no recipients makes it `none`, as does a missing secrets file, which `Recipients` returns as no keys rather than an error (`recipients.go:82-84`), so `none` does not show that a state exists and holds no keys (`doctor_crypto.go:73-79`). |
| 23 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entry at 2026-12-07T12:32:10Z)* **`crypto.secrets` warns while the header's keys parse to more than one suite.** sops writes a mixed set without complaint (`logs/rfc-0077.md:46-56`), and RFC 0077 decision 1 holds such a file as weak as its classical keys, though under `compatible` §5.4 requires nothing. The warning names the count of each suite, and its remedy is `secret recipients remove` (`doctor_crypto.go:36-39`, `:103-123`). It is P1's only outcome other than ok. A key no parser accepts is counted `unknown` and is no second suite, so an `unknown` key beside keys of one suite does not warn (`doctor_crypto.go:118-123`). |
| 24 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entry at 2026-12-07T12:32:30Z)* **P1 is documented in the `doctor` reference, and §7's explanation page waits.** That page describes migrations, re-encryption and enforcement that no release has, and the site takes no design that has not shipped (`CONTRIBUTING.md:66`). P1 adds the report to the `doctor` reference, under "What protects what" (`pages/docs/reference/commands.md:563-595`). The explanation page arrives with the first phase that changes what a machine does. The security model page §7 gives a line per purpose to does not exist, so that line goes into `explanation/secrets.md`'s "What this does not defend against" (`secrets.md:133-138`), where P1 added none. |
| 25 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0076.md`, the unlisted entries at 2026-12-07T12:31:40Z and 12:33:20Z)* **Secrets' `verified` is what `secrets.sops-hybrid` found in the same run, read and never re-run.** The plan had it `unknown`, with the sops version shown beside it and never as evidence (§5.1, 5). RFC 0077 P1 built its §5.3 probe as a check of its own, behind the optional `ports.SOPSProber`, run once per `doctor` run (0077 decision 29). `doctor` runs its checks in order (`preflight.go:89-95`) and hands the probe a result it fills, which `crypto.secrets` reads later in the run (`doctor.go:243-245`, `:360`, `:1839-1851`). The column is the sops version that round-trips a hybrid key, or `failed:` and the step that failed, or `unknown` when nothing probed sops in that run, as when the secret store is not sops (`doctor_crypto.go:128-137`). The probe still runs once. |
| 26 | `ASSUMED` | *(2026-12-07, from P1's build and #632's review; see `logs/rfc-0076.md`, the unlisted entries at 2026-12-07T12:31:40Z and 12:33:40Z)* **Release's `verified` names the minisign signature the release record holds, and says `not recorded` for each trusted suite it does not.** RFC 0078 P1 keeps one minisign key id in the release record and stores no result per suite (0078 decision 30, `domain/release.go:151-170`), so the record cannot say whether an ML-DSA signature was checked when the release was staged. When the record holds a signature, `verified` names its key and the operation that staged the installed release. Then it says `<suite> not recorded` for each suite of `policy.signing_keys` the record does not name, minisign's included when the record holds none, rather than leaving a trusted suite out as if none were trusted (`doctor_crypto.go:142-166`, `crypto_report_test.go:215-220`). With no trusted key and no signature it reads `none recorded for the installed release`, and with no release installed, `unknown`. This holds until 0078 P4 decides what a release records. |
| 27 | `ASSUMED` | *(2026-12-10, from RFC 0077 P3's build; see `logs/rfc-0077.md`, unlisted, entries at 2026-12-09T15:37:41Z, 2026-12-10T13:20:00Z and 13:20:10Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decisions 7 and 8: the secrets floor's break-glass is `installation import --lower-floor secrets`.** §5.3 has a lowering be one explicit operation, never a flag on a routine command, that journals itself, emits an attestation and shows in the fleet row. Import replaces an installation and is not routine, so the lowering is named there. The flag lets an export with a lower secrets floor, or with keys of another suite than the machine identity's, replace the installation; the import journals it and writes an attestation (RFC 0077 decisions 43 and 56, `recovery.go:402-404`, `:560-562`). It shows in the fleet row from decision 10's bump, not before. Nothing else lowers a floor. The flag was ruled by the author on 2026-12-09, before RFC 0077 P3's build, as leaned. |
| 28 | `ASSUMED` | *(2026-12-10, from RFC 0077 P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-10T12:45:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **The export's `api_version` stays; the installation's schema is what refuses the floor.** §5.3 has the export gain the section under an `api_version` bump older managers refuse. The export carries the installation record whole, `crypto` included, at installation schema 30, which a 0.24 manager, reading 29, refuses by version, exit 9 (`installation.go:159`, `:1327`, `export.go:146-154`). A bump would refuse nothing more (RFC 0077 decision 55). |
| 29 | `ASSUMED` | *(2026-12-10, from RFC 0077 P3's build; see `logs/rfc-0077.md`, RFC 0077 decision 8, entry at 2026-12-09T20:47:54Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 11: `crypto.secrets` records when the state moved, not until when the old keys matter.** Decision 11 has morzer record which legacy keys an installation still holds for old backups and until when. The section holds `mode`, `since` and `recovery_proved`, as §5.3's example does (`crypto.go:36-48`). An old key matters while a backup taken before `since` is retained, which `doctor` reads from the backups, since a stored date would go stale when the retention policy changes or a backup is pruned (RFC 0077 decision 49). |

## 12. Phasing

- **P1 — the report (G0).** The §5.4 columns in `doctor`, read-only, from
  what exists today: recipient kinds and suites from the SOPS header, the
  sops version, signature algorithms of trusted keys. No state change, no
  schema bump. Can ship before either 0077 or 0078.
- **P2 — the section.** Lands with the first writer of 0077 P3 or 0078 P3,
  not alone: a section with no field in it is a schema bump that buys
  nothing.
- Everything else is 0077's and 0078's, ordered by §5.5.
