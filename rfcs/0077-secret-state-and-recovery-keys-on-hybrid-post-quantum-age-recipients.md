# RFC 0077 — Secret state and recovery keys on hybrid post-quantum age recipients

- **Status:** 📝 Draft — design ruled, P4 **not scheduled**. Proposed
  2026-12-05 and ruled by the author the same day: rows 4, 6, 7, 8, 12 and
  14, each its lean, row 6 resting on a measurement of sops, made the same
  day (§10). Rows 17–19 were proposed by execution the same day and ruled
  as leaned, and rows 20–22 were proposed by review of #556 and ruled as
  leaned. P1 shipped in #625. Rows 23–32 record what its build added, from
  [logs/rfc-0077.md](../logs/rfc-0077.md), accepted by the author in #630.
  P2, new keys, shipped in #651, in P1's release (row 33). Rows 33–40 record
  what its build added, from the same log, accepted by the author in #652.
  P3, the migration, shipped in #654, #655, #669, #678 and #680, after
  0.24.0. Rows 41–56 record what its build added, from the same log,
  accepted by the author in #684. Rows 57 and 58 record two gaps #686
  closed after it, from the same log, accepted by the author in #690. Rows 1–3 are
  `LOCKED`.
- **Scope:** Moves every age recipient morzer generates or accepts from
  X25519 alone to age's hybrid ML-KEM-768 + X25519 recipient (`age1pq1…`,
  identity `AGE-SECRET-KEY-PQ-1…`), and moves an existing installation across
  without stranding its recovery key. It keeps SOPS, age's format, the
  `SecretStore` and `RecoverableSecretStore` ports, the three recipient kinds,
  `atomicfs` and the engine. What changes: one recipient parser for the whole
  binary, which refuses a set that mixes classical and hybrid keys; a sops
  floor and a probe; hybrid recovery-key generation and an opt-in for new
  installations; and one engine operation that replaces an installation's
  whole recipient set at once, with a plan, a journal, a verification through
  the new keys and a resumable commit. Backups, the export, support bundles,
  desired state and facts follow, because they all go through the same parser.
  **Contract changes:** the `crypto.secrets` section in the installation state
  ([0076](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in.md)
  §5.3, a schema bump), an export `api_version` bump, a fleet row schema bump,
  and a new secret generator in the manifest behind `min_manager_version`.
  **Out of scope:** signatures (0078); an encryption format of morzer's own;
  ML-KEM-1024 or any recipient age does not standardise; SSH, passphrase,
  plugin and hardware recipients; and rotating the secret values themselves,
  which this RFC tells the operator to do and does not do for them.
- **Related:** [`internal/infra/agecrypt/agecrypt.go`](../internal/infra/agecrypt/agecrypt.go)
  (`Encrypt`, `Decrypt`, `ValidateRecipient`, `parseRecipient`);
  [`internal/adapters/secrets/sopsage/recipients.go`](../internal/adapters/secrets/sopsage/recipients.go)
  (`Recipients`, `ReencryptFor`, `ImportState`, `PublicKeyFromIdentityFile`,
  `GenerateIdentity`, `ValidateRecipient`);
  [`sopsage.go`](../internal/adapters/secrets/sopsage/sopsage.go)
  (`sopsEnv`, `saveWithRecipients`, `recipientsForEncrypt`);
  [`generate.go`](../internal/adapters/secrets/sopsage/generate.go);
  [`internal/ports/secrets.go`](../internal/ports/secrets.go);
  [`internal/adapters/backup/hookbackup/backup.go`](../internal/adapters/backup/hookbackup/backup.go)
  (`captureExport`, `recoveryRecipients`, `encryptComponents`);
  [`internal/lifecycle/ops/recovery.go`](../internal/lifecycle/ops/recovery.go)
  (`stepAdoptSecretState`); [`recovery_backup.go`](../internal/lifecycle/ops/recovery_backup.go);
  [`support.go`](../internal/lifecycle/ops/support.go) (`supportRecipients`);
  [`state.go`](../internal/lifecycle/ops/state.go); [`facts.go`](../internal/lifecycle/ops/facts.go);
  [`settings.go`](../internal/lifecycle/ops/settings.go) (`sync.recipient`);
  [`doctor.go`](../internal/lifecycle/ops/doctor.go) (`sopsToolCheck`);
  [`internal/cli/secret.go`](../internal/cli/secret.go) (`generate-recovery-key`);
  [`internal/domain/export.go`](../internal/domain/export.go);
  [0003](0003-secrets-recovery-and-onboarding.md) (SOPS and age, the offline
  recovery key); [0017](0017-recovery-artifacts.md) (the export in a backup,
  decision 11); [0024](0024-the-support-bundle.md) (decision 3a);
  [0036](0036-generating-a-secret-a-new-release-declares.md);
  [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
  (the age recipient in the fleet row); [0076](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in.md);
  [0078](0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations.md).
  Upstream: [age releases](https://github.com/FiloSottile/age/releases),
  [C2SP age](https://c2sp.org/age), [SOPS changelog](https://github.com/getsops/sops/blob/main/CHANGELOG.md),
  [draft-ietf-hpke-pq](https://datatracker.ietf.org/doc/draft-ietf-hpke-pq/).
- **Origin:** M1, "post-quantum secret encryption and recovery, minimally
  disruptive migration", from the Morze cryptographic resilience program's
  proposals of 2026-12-04, written against commit `cf4811b`. None of the files
  it cites changed between that commit and this one, so its line ranges were
  checked as written; §3.9 lists where they did not hold.

---

## 1. Summary

Every key morzer makes is X25519, and every key it accepts is parsed as
X25519, in two parsers that agree by convention. The age module morzer
already pins, v1.3.2, has the hybrid recipient, so nothing upstream needs to
move: the change is one parser in `agecrypt` that knows both suites, used by
`sopsage` too, and a rule that a recipient set is all one suite.

age enforces that rule itself for every archive morzer writes. SOPS does not:
it wraps its data key to each recipient separately, so a mixed set is readable
by its weakest key. morzer refuses mixed sets in every write path, which means
an installation cannot drift across one key at a time. It crosses in one
operation, `secret recipients migrate` (the name is row 7's), that stages a
new machine identity, re-encrypts the state to the complete hybrid set with a
fresh SOPS data key, proves the new state opens with the staged key and that
the operator holds each new recovery key, journals its intent and commits
three files and the `crypto.secrets` mode so that a crash leaves either the
old set or the new one, never a mixture.

Readers ship first (P1): every manager, authority and vendor tool can parse a
hybrid recipient, and `doctor` checks that the host's sops can round-trip one,
before any installation writes one.

## 2. Motivation

0076 §2 has the threat. What is specific here:

- **Everything that leaves a machine encrypted is encrypted to these keys.**
  Backups encrypt every component except `backup.json` to the SOPS recipient
  set (`hookbackup/backup.go:413-431`), and push it to a target a third party
  operates. The export inside a backup goes to the recovery keys alone
  (`:542-616`). Desired-state documents and facts sit in buckets and git
  repositories (`state.go:218`, `facts.go:344`). Each wraps its file key to
  X25519 today.
- **The SOPS document wraps its data key to every recipient.** Anyone who
  later opens one X25519 stanza in a copied `secrets.sops.yaml` — from an
  export, an old backup, a laptop — has every value in it.
- **A recipient set cannot be moved one key at a time.** Once the parser
  accepts hybrid keys, age refuses to encrypt to a mixed set ("incompatible
  recipients: can't mix post-quantum and classic recipients", measured
  against v1.3.2), so every backup of a half-migrated installation would
  fail; SOPS would accept the same mixture and protect nothing. The move has
  to be whole and atomic, and recovery has to survive it.

## 3. Current state

### 3.1 Parsing and generating keys

| Site | What it does |
| --- | --- |
| `agecrypt.go:142-149` `parseRecipient` | `age.ParseX25519Recipient`; hint "age public keys start with `age1` and are 62 characters long" |
| `agecrypt.go:137-140` `ValidateRecipient` | the same parse, deliberately, for callers that check before work: `state.go:140`, `:199`; `settings.go:595`; `support.go:685` |
| `agecrypt.go:103` in `Decrypt` | `age.ParseIdentities`, which at v1.3.2 already returns a `*HybridIdentity` for an `AGE-SECRET-KEY-PQ-1` line (age `parse.go:42-43`) |
| `recipients.go:460-470` `sopsage.ValidateRecipient` | a second `ParseX25519Recipient`, same hint, used by `AddRecipient` and `ReencryptFor` |
| `recipients.go:392-426` `PublicKeyFromIdentityFile` | parses the identity, then refuses anything but `*age.X25519Identity` ("is not an X25519 key", `:420-424`) |
| `recipients.go:434-454` `GenerateIdentity` | `age.GenerateX25519Identity`, written 0400 under a 0700 directory through `atomicfs` |
| callers of `GenerateIdentity` | `EnsureIdentity` at `init` (`init.go:609`), `secret recipients generate-recovery-key <path>` (`cli/secret.go:397-412`), the init wizard (`init_wizard.go:336`) |
| callers of `PublicKeyFromIdentityFile`, through `IdentityPublicKey` | `installation import`'s check of the recovery identity before anything is created (`recovery.go:475-483`); `doctor`'s fatal `secrets.identity` (`doctor.go:620`); `BackupRecipients` before the state exists (`recovery.go:183-204`) |
| `generate.go:47-52` | the `age-key` secret generator (`domain/secret.go:131-133`, schema enum in `schemas/selfhost-v1alpha1-secrets.json`), for applications: `age.GenerateX25519Identity`, private half only |
| `fleet.go:501`, `:755` | the fleet row's `AgeRecipient`, passed through `boundedText` on write and on read, which cuts at `MaxAttestedText = 300` and appends "… [truncated]" (`attestation.go:343-386`) |

So `Decrypt` reads hybrid archives today, given a hybrid identity file; nothing
else accepts a hybrid key. A hybrid **recovery** identity is refused by
`installation import` before it reads anything, so today an operator holding
one could not rebuild a machine with it. A hybrid **machine** identity fails
`doctor`'s fatal identity check, leaves no key marked `machine` in
`Recipients` (the parse error is discarded, `recipients.go:96`), breaks
`recipientsForEncrypt` on a new file, and makes `EnsureIdentity` refuse to
replace an identity it cannot parse (`recipients.go:484-501`). And a hybrid
recipient published in a fleet row arrives at the authority as its first 300
characters, which `state publish` then rejects as "no age recipient"
(`state.go:199`).

### 3.2 SOPS

sops runs as an external binary with the identity passed by path in
`SOPS_AGE_KEY_FILE` (`sopsage.go:169-178`). Encryption is
`sops --encrypt --age <keys joined by commas> --input-type json --output-type
yaml … --encrypted-regex ^(values)$ /dev/stdin`, plaintext on stdin, and the
result written 0600 through `atomicfs.WriteFile` (`sopsage.go:313-352`). Every
write re-uses the recipient list in the file's own header
(`recipientsForEncrypt`, `sopsage.go:360-378`), so `secret set` never drops a
recovery key. Changing recipients decrypts and re-encrypts through this
package, with a fresh SOPS data key, and deliberately never uses `sops
updatekeys`, which reads its list from a `.sops.yaml` (`recipients.go:373-382`).

morzer neither ships nor pins sops on a host. `doctor` and preflight accept it
"at any version" (`doctor.go:1676-1680`). CI installs 3.13.3, checksum-verified
(`ci.yml:47`, `.github/scripts/install-sops.sh`), and the macOS install guide
names 3.13.3 (`installation.md:135`); a Linux host brings whatever its
operator installed.

### 3.3 Recipients and their kinds

The key list comes from the SOPS header, read without a key
(`recipients.go:20-31`, `:79-126`). A sidecar, `secrets.recipients.yaml`
(0640, `:51-76`), records each key's kind and comment; a lost or unparsable
sidecar degrades the display only. The machine's kind is set by comparing with
its own identity, never from the sidecar (`:111-116`). There are three kinds,
`machine`, `recovery`, `operator` (`ports/secrets.go:178-188`). The recovery
kind is the one fact still taken from the sidecar alone: `doctor`'s "no
recovery recipient" and the export's recovery list
(`hookbackup/backup.go:609-616`) both depend on it.

### 3.4 Changing the set

`ReencryptFor` (`recipients.go:265-308`) refuses an empty set, validates each
key, takes the `secrets` lock (`sopsage.go:102`), re-encrypts the state and
then writes the sidecar: two atomic writes, not one. Its only caller is
`installation import`'s `adopt-secret-state` step (`recovery.go:775-840`),
which reads through the recovery identity, re-encrypts for the machine key
`create-identity` minted (only if none existed, `init.go:605-607`) plus the
export's non-machine recipients, drops the old machine key, and verifies by
loading through the new key. It is marked `OnFailure: Compensate` but has no
`Compensate` function. That step is the pattern this RFC's migration follows,
with the compensation it lacks. `secret recipients add` and `remove`
(`cli/secret.go:363`, `:387`) are not engine operations at all: no plan, no
journal, only the `secrets` lock.

### 3.5 Archives

| Archive | Recipients | Code |
| --- | --- | --- |
| backup components | the SOPS set; every component except `backup.json` | `hookbackup/backup.go:413-431`, `:685-705` |
| the export component | recovery keys named in the export, alone; skipped if none | `:542-616` |
| support bundle | the vendor's, from the manifest extension `morzer.dev/support`; plaintext and an omission when none are declared; a malformed list is refused | `support.go:640-692`, `support_recipients.go:47` |
| desired state | the machine's recipient from its fleet row, plus any the authority adds | `state.go:139-143`, `:199-218` |
| facts | `sync.recipient`, the authority's | `facts.go:344`, `settings.go:591-596` |

An authority that cannot parse a row's recipient refuses with "the row …
carries no age recipient", hinted "published by a manager older than desired
state; upgrade that machine" (`state.go:199-202`): true today, and wrong the
day a newer machine publishes a hybrid recipient to an older authority.

### 3.6 Export and import

The export carries the SOPS document byte for byte and each recipient's kind
(`export.go:74-99`), under an `api_version` an older manager refuses
(`:129-134`). `ImportState` checks only that the header names at least one age
recipient before writing (`recipients.go:346-370`). Restoring from a backup
decrypts the export with the recovery identity and refuses an unencrypted one
(`recovery_backup.go:328-350`). `backup verify` checks checksums only; it
takes no identity (`cli/commands.go:1199-1238`).

### 3.7 State versioning

`InstallationSchemaVersion = 27`, refused when newer (`installation.go:147`,
`:1287-1293`); fleet rows at schema 7 (`fleet.go:44`), a newer one refused
(`fleet.go:692-698`); backup manifests at schema 4
(`hookbackup/backup.go:63`, refused when newer at `:1325`). The SOPS file and
the sidecar carry no version of morzer's. Objects on a target are bounded at
1 MiB (`ports/target.go:183`); the fleet row's text fields at 300 characters
(§3.1).

### 3.8 Upstream, at the pinned versions

- **age v1.3.2** (`go.mod:6`) has `HybridRecipient`, `HybridIdentity`,
  `ParseHybridRecipient`, `ParseHybridIdentity` and `GenerateHybridIdentity`
  (`pq.go:28-179` in the module), over `filippo.io/hpke` v0.4.0, already in
  the module graph (`go.mod:36`), which uses Go's `crypto/mlkem`. The stanza
  type is `mlkem768x25519`; `WrapWithLabels` returns a `postquantum` label so
  `age.Encrypt` refuses to mix it with classical recipients (`age.go:91-134`).
  Measured: a hybrid recipient is 1,959 characters (X25519: 62), a hybrid
  identity 77 (X25519: 74), and one hybrid stanza puts about 1.5 KiB in an
  archive's header. No module upgrade is needed.
- **age v1.4.0** ("post-quantum by default", assets dated 2026-12-01) makes
  `age-keygen` default to hybrid keys; v1.3.0 introduced them (age releases
  page, read 2026-12-05). Upgrading is not required for this RFC.
- **The C2SP age spec** defines the `mlkem768x25519` stanza and says "the
  same file SHOULD NOT be encrypted to both this recipient type and to other
  non-quantum-resistant recipient types" (c2sp.org/age, read 2026-12-05). It
  cites draft-ietf-hpke-pq-03; the draft is at -05, still an Internet-Draft,
  last updated 2026-07-06 (datatracker, read 2026-12-05).
- **SOPS** added hybrid age identities in 3.12.0 ("Age: support hybrid
  post-quantum identities"); 3.12.1 is a re-release of 3.12.0 with no code
  changes; 3.12.2 has no age item; the newest listed is 3.13.3, which fixes a
  MAC bug 3.13.2 introduced for YAML sequences carrying a comment (SOPS
  CHANGELOG, undated entries, read 2026-12-05). ~~**Not confirmed:** that
  `sops --encrypt --age` accepts `age1pq1` keys and records them under the
  header's `sops.age[].recipient`, which `Recipients` reads, and what it does
  with a mixed list. P1's first task is to measure both on 3.13.3.~~ Both
  measured on 3.13.3 on 2026-12-05; §10 has the result.

### 3.9 Where the source proposal did not hold

- **"Upgrade SOPS to a tested patched release ≥ 3.12.2."** morzer ships no
  sops, and CI already runs 3.13.3. The gap is that preflight and `doctor`
  accept any version (§3.2). The changelog gives no age reason for 3.12.2
  over 3.12.0.
- **agecrypt "X25519-only recipient parser, `age.ParseIdentities`."**
  Accurate, but it follows that `Decrypt` already reads hybrid archives; the
  proposal does not say so.
- **The sidecar as "not trusted evidence".** Already so for the key list and
  the machine kind (§3.3); the remaining dependence is the recovery kind.
- **"Distinguish backup encryption coverage of export vs application
  volumes"; "never promise all app data encrypted until per-volume/hook
  coverage audited."** Every component, hook artifacts and volume captures
  included, is age-encrypted except `backup.json` (§3.5). What is not covered
  is the manifest, which carries checksums and is unauthenticated (0078), and
  whatever the target itself does.
- **Support and backup "recipient roles".** There are none. Support
  recipients are the vendor's, in its manifest; backups use the SOPS set and
  the export uses the recovery kind.
- **"`recovery_backup.go`: backup export component is encrypted to recovery
  recipients only."** The encryption is in `hookbackup/backup.go`;
  `recovery_backup.go` decrypts it.
- **`generate-recovery-key --suite age-hybrid`** was proposed as new; the
  command exists (`cli/secret.go:397`), the flag does not.
- **Not in the proposal at all:** desired state, facts, `sync.recipient` and
  the fleet row's age recipient (§3.5), which make every authority a reader
  that has to upgrade first; the 300-character bound that truncates a hybrid
  recipient in that row (§3.1); `installation import` refusing a hybrid
  recovery identity, which makes P1 a precondition of any hybrid recovery key
  being usable at all; and age's own refusal of mixed sets, which turns a
  half-migrated installation into one whose backups fail.
- **"For declared `age` secret generator".** The generator is `age-key`
  (`domain/secret.go:133`).
- **Confirmed as written:** `GenerateIdentity` and `ValidateRecipient` are
  X25519-only; `ReencryptFor` replaces the state in place and the sidecar
  separately; the re-encrypt is a full one, not `updatekeys`; the export
  copies ciphertext byte for byte.

## 4. Goals / Non-goals

**Goals**

- An installation whose every active recipient is hybrid, reached from today's
  state by one planned, journaled, resumable operation.
- No moment at which the installation's secrets are readable by a mixture, or
  by nobody.
- The offline recovery key keeps working across the move: old backups with
  the old key, new state with the new one, and a proof that the operator holds
  the new one before the old one stops mattering.
- Every reader upgraded before any writer: managers, authorities, vendors.

**Non-goals**

- **A format of morzer's own.** age and SOPS are the reviewed formats; an
  in-house envelope would be the one component nobody else reviews.
- **ML-KEM-1024, or a second post-quantum family.** age standardises one
  hybrid recipient at category 3; a stronger one would be a private format.
  It is classical + post-quantum diversity, not two post-quantum families, and
  the docs say so.
- **Forward secrecy.** A static recipient has none; a hybrid one does not
  change that.
- **Changing what the `age-key` secret generator produces.** Applications
  consume that value; its wire meaning is theirs (row 9).

## 5. Design

### 5.1 One parser

`agecrypt` becomes the only place a recipient or identity string is parsed:

```go
// internal/infra/agecrypt — illustrative
type Suite string

const (
	SuiteX25519 Suite = "age-x25519"         // age1…
	SuiteHybrid Suite = "age-mlkem768x25519" // age1pq1…
)

func ParseRecipient(key string) (age.Recipient, Suite, error)
func ValidateSet(keys []string) (Suite, error) // empty, duplicate, mixed: refused
func PublicKeyFromIdentity(data []byte) (string, Suite, error)
func GenerateIdentity(s Suite) (identity, recipient string, err error)
```

`sopsage.ValidateRecipient`, `PublicKeyFromIdentityFile` and
`GenerateIdentity` call these, and the domain never imports `age`. The suite
comes from which upstream parser succeeded, never from a prefix test of
morzer's own, a sidecar or a manifest. SSH, scrypt, plugin and tag recipients
are refused, as today. Errors never quote an identity (the existing rule,
`recipients.go:408-416`), abbreviate a recipient as `short` and `truncateKey`
already do, and stop saying "62 characters".

### 5.2 A set is one suite

`ValidateSet` runs on every write of a recipient set: `AddRecipient`,
`ReencryptFor`, `saveWithRecipients` (so a `secret set` on a hand-edited
mixed file refuses rather than re-writes it), backups, support bundles,
desired-state publish and facts. For archives, age would refuse anyway; the
check moves the refusal before any work and names the mixture. For SOPS it is
the only protection there is.

Consequence: `secret recipients add age1pq1…` on a classical installation is
refused, with a hint naming the migration. There is no path across one key at
a time, by design.

### 5.3 The sops floor and probe

Preflight and `doctor` hold sops to a minimum version (row 6), and `doctor`
adds a probe: in a private temporary directory, encrypt a two-value document
to a throwaway hybrid identity generated for the probe, decrypt it, compare,
and check the header names only the hybrid recipient; then do the same with
a mixed list and record what sops did. A probe failure is a `doctor` warning
under `compatible` and a refusal under `hybrid`, and the migration (§5.5)
runs the probe as its first step, as a hybrid import does before anything
is created (row 21). `--version` alone is not evidence (0076
§5.1, 5).

### 5.4 New keys

- `secret recipients generate-recovery-key <path>` gains a suite choice
  (row 7), defaulting to X25519 until 0076 row 9 flips it. It runs on the
  offline host and prints the public key, as now.
- `init` on a new installation can be told to start hybrid: machine and
  recovery keys both hybrid, so the first SOPS write is already one suite.
  Refused if the probe fails.
- A new secret generator, `age-hybrid-key` (row 9), emits a hybrid identity
  for applications that ask for one, behind a `min_manager_version`. The
  `age-key` generator keeps meaning X25519.

### 5.5 The migration operation

One engine operation on one installation, holding its deployment lock and the
`secrets` lock for its whole length (the order the existing operations take
them in; a nested acquisition in the other order is a defect to look for in
review). While it runs, `secret set`, `edit`, `render`, `backup`, `restore`,
`update`, `apply` and `config apply` wait or refuse as they do for any held
lock.

```text
morzer secret recipients migrate --to hybrid \
    --recovery age1pq1… [--recovery age1pq1…] [--operator age1pq1…] [--dry-run]

plan
  probe       sops 3.13.3 round-trips a hybrid fixture         ok
  recipients  machine  (new, staged)        age-mlkem768x25519
              recovery age1pq1qy…k3m9 (new) age-mlkem768x25519
              operator age1pq1xz…p0r2 (new) age-mlkem768x25519
  dropped     machine  age1v6…8ffq, recovery age1zk…ry2c, operator age1q4…mm0d
  secrets     14 values re-encrypted with a fresh data key; none printed
  proof       a challenge is encrypted to each new recovery key; answer with
              --recovery-answer before commit
  afterwards  a backup to the new set; old ciphertext elsewhere stays readable
              by the old keys — rotate: db_password, api_token (generated)
```

Steps, each journaled with its id and the digests of what it wrote, never a
value or an identity:

1. **probe** — §5.3. Read-only.
2. **validate** — the new set is non-empty, one suite, has a machine key and
   at least one recovery key, no duplicates. Every key *not* being generated
   by the operation is supplied on the command; nothing is carried across
   from the old set, since every old key is classical.
3. **prove recovery** — a random challenge, encrypted to each new recovery
   key, is printed in the plan; the operator decrypts it on the offline host
   and passes it back. Without every answer the operation stops before
   anything is staged (row 5).
4. **stage identity** — a new hybrid machine identity at a staged path beside
   the current one, 0400, created exclusively, never over an existing file.
5. **stage state** — decrypt through the current identity, encrypt to the new
   set (the existing full re-encrypt, so a fresh SOPS data key), and write the
   SOPS file and sidecar at staged paths, 0600 and 0640. The values and each
   `changedAt` are carried as they are.
6. **verify** — the staged state decrypts through the staged identity and
   matches what was loaded, compared in memory; its header lists only the new
   keys, all hybrid; the *current* identity fails to open it. Then render to a
   private scratch directory and compare file by file, with the render owner.
7. **commit** — write an intent record (old and new digests, paths), then
   rename identity, state and sidecar into place, then write
   `crypto.secrets.mode: hybrid` (0076 §5.3; this is the write that carries
   the schema bump), then remove the intent. The previous identity and state
   are kept beside them as `.previous`, 0400 and 0600, until `secret
   recipients migrate --finish` removes them after a verified backup (row 8).
8. **after** — take a backup to the new set, and publish the fleet row with
   the new recipient.

**Undo.** Before commit, compensation removes staged files; the old state was
never touched. After commit there is no automatic way back to classical: that
is the floor (0076 rows 3 and 7). An operator who must go back uses the
`.previous` files through break-glass, which journals and attests it.

### 5.6 After a crash

| Last durable state | On the next run |
| --- | --- |
| plan or probe only | nothing staged; the old set is untouched |
| staged, not verified | staged files removed, or verification resumed on `--resume` |
| verified, no intent | as above; the intent is what makes a commit resumable |
| intent written, renames partial | the digests decide: complete the new set, or put the old one back; a set matching neither is refused and named, never guessed |
| renames done, mode not written | finish the mode write; every write path already refuses a mixed set, and the files are all hybrid |
| committed | postcommit steps (backup, row) resume; no classical fallback |

Every other operation on the installation refuses while an intent record
exists, and `doctor` reports it. Same filesystem, `fsync` of files and
directories before each rename, the existing `atomicfs` rules.

### 5.7 Everything else the parser reaches

- **Backups.** No format change: hybrid stanzas live inside the `.age` files.
  A backup of a hybrid installation needs a hybrid recovery key for its export
  component, which the migration guarantees. Old backups keep opening with the
  old recovery identity through `installation import --from-backup
  --identity`, because `Decrypt` parses both.
- **Export and import.** The export gains `crypto.secrets` and each
  recipient's suite (display only; the suite is re-derived on import). Import
  of a classical export into a fresh machine stays classical; the operator
  migrates afterwards. Import into a manager whose state says `hybrid`
  refuses a classical export unless break-glass names the lowering (0076
  row 8), and a legacy restore re-encrypts to a hybrid set immediately.
  With the lowering named, import moves the target's hybrid machine
  identity aside before minting one in the export's suite (row 20); an
  import stopped after the move is finished by running it again (row 22).
- **Support bundles.** A vendor may declare hybrid recipients once its
  supported managers include P1, by raising `min_manager_version`. An older
  manager meets a key it cannot parse and refuses, which RFC 0024 decision 3a
  already requires; a mixed declaration is refused.
- **Desired state and facts.** An authority on P1 encrypts to a hybrid row
  recipient; extra `--recipient` keys must be the same suite as the row's;
  the misleading hint at `state.go:199-202` says what it actually found.
  `sync.recipient` accepts a hybrid key.
- **Fleet row.** `AgeRecipient` gets a bound of its own, sized by suite
  (a hybrid recipient is 1,959 characters), instead of the 300 every other
  text field takes, on read from P1 and on write from P3; and a machine
  that writes a hybrid recipient writes the next fleet schema, so an authority
  that predates P1 refuses the row by version (`fleet.go:692-698`) instead of
  truncating the key and reporting it missing. The same row carries the
  recipient's suite and the `crypto.secrets` mode (0076 row 10). The whole
  row stays far inside the 1 MiB object bound.

### 5.8 What the switch does not undo

Every surface that reports `hybrid` also says it: a copy of the old SOPS
document, an old backup or an old export is as readable as it ever was, by the
old keys and by anyone who later breaks X25519. The migration's plan lists
secrets whose `changedAt` predates it, separating generated ones (`secret
rotate` works) from operator-set ones; credentials worth rotating are the
operator's call, and docs say which kinds (database passwords, API tokens,
cloud credentials). Deleting an old key does not delete a recorded
ciphertext.

### 5.9 Alternatives considered

- **Add hybrid keys one at a time, as `secret recipients add` does for
  classical ones.** Smallest change, and unsafe: SOPS protects a mixed set at
  the strength of its weakest key, and age refuses to back it up. Rejected.
- **Generation directories with an active pointer**, so commit is one rename.
  One rename cannot cover the identity, the state, the sidecar and the
  installation state together, and every path that reads them (systemd and
  launchd units, the render, other tools) would have to go through a resolver
  that nothing enforces. The intent record over fixed paths needs no new
  resolver. Rejected: row 4 rules staged files, as leaned.
- **A dual ciphertext**, old and new documents side by side for a transition.
  The old one is still the weak one, and it would travel in exports and
  backups. Rejected.
- **Replace SOPS with age directly.** Removes a binary and the floor problem,
  and changes the on-disk format of every installation, `secret edit`'s
  contract and RFC 0003's design for a gain this RFC does not need.

## 6. Tests

- Real age vectors: X25519 and hybrid recipients and identities parse to the
  right suite; malformed, oversized, wrong-prefix, SSH and plugin keys are
  refused; no error text contains an identity.
- `ValidateSet` refuses empty, duplicate and mixed sets, independently of
  what sops or age would do.
- The real-sops contract suite, on the floor version and on CI's: a hybrid
  set round-trips, the header lists `age1pq1` keys where `Recipients` reads
  them, and a mixed set is refused by morzer before sops runs.
- The migration: the plan prints no value or identity; a fault injected at
  every staged write, `fsync`, rename and the mode write leaves the old set or
  the new one, never a mixture (the old manager's behaviour after the bump is
  the existing newer-schema refusal); a concurrent `secret set` or `backup`
  waits; a symlink at a staged path is refused; disk full before commit
  leaves the old set.
- Recovery: a backup taken after migration restores onto a new host with only
  the new recovery identity, preserving the installation id and minting a
  fresh machine key; a backup taken before it still restores with only the
  old one; the old identity fails on the new state.
- Authorities: a P1 authority encrypts to a hybrid row; a pre-P1 manager's
  refusal of the same row is asserted, so the readers-first order is tested
  rather than assumed. A fleet row carrying a hybrid recipient round-trips
  whole through publish and list.
- `installation import`, from an export and from a backup, with a hybrid
  recovery identity; `doctor`'s identity check on a hybrid machine identity.
  A hybrid import whose probe fails is refused before anything is created.
  An import that fails after the identity move holds `apply` until the
  same import, run again, finishes it, and the moved identity is still there.
- A wrong `--recovery-answer` stops the operation before anything is staged.
- The fake store's recipient check (`test/fakes/fakes.go`, a prefix test)
  goes through the real parser, so the suites that use the fake cannot pass on
  keys the real store refuses.

## 7. Docs

- The secrets explanation: the suites, why a set is one suite, and what a
  switch does not undo.
- An operating page: migrating an installation, start to finish, including
  generating the new recovery key offline, answering the challenge, the
  backup afterwards, keeping the old recovery key for old backups and until
  when, and which secrets to rotate.
- The recovery guide gains the legacy restore: old backup, old key, isolated,
  re-encrypted straight away.
- The secret-command and manifest references: the suite flag, `age-hybrid-key`,
  and the sops floor in the requirements table (`installation.md:281`).

## 8. Out of scope

- **Hardware or plugin recipients** (YubiKey, `age1tag`/`age1tagpq` — v1.4.0
  changes their stanzas). After a recovery and compatibility proof of their
  own; not needed to migrate.
- **Re-encrypting old backups on their targets.** The old ciphertext stays
  readable by the old keys whatever morzer does with a new copy; the honest
  answer is retention and rotation of the values, not a rewrite.
- **Moving off SOPS** (§5.9).

## 9. Risks

- **The hybrid KEM's specification is a draft.** age's stanza rests on
  draft-ietf-hpke-pq, at -05 and not an RFC; a change to the draft would be a
  new age stanza, and morzer would follow age. The suite names are immutable
  so a new construction is a new name (0076 §5.1, 2).
- **A host's sops cannot read hybrid state.** The floor and the probe refuse
  before the migration, but a host whose sops is downgraded afterwards fails
  every secret operation. `doctor` says why; nothing falls back.
- **The challenge answer is skipped in practice** by an operator who pastes
  it from the online host. The docs say where to decrypt it; the operation
  cannot tell.
- **`.previous` files keep the old identity on the host**, which is what
  makes break-glass possible and what an attacker on the host would want.
  Row 8.

## 10. Unresolved questions

- ~~What sops 3.13.3 writes for an `age1pq1` key, and does with a mixed list
  (§3.8). Measured in P1 before any code depends on it.~~ Measured
  2026-12-05. It encrypts to an `age1pq1` key and records the whole key
  under `sops.age[].recipient`, and it decrypts through a hybrid identity in
  `SOPS_AGE_KEY_FILE`. It also accepts a list that mixes a hybrid and an
  X25519 key, with exit 0, so morzer's refusal (row 1) is the only one there
  is. See logs/rfc-0077.md (decision 6, 2026-12-05T02:48:58Z).
- ~~The sops floor's value (row 6), settled by running the contract suite on
  each candidate.~~ Ruled 3.13.3 on 2026-12-05; the measurement above is what
  that rests on.
- ~~Whether `Recipients`' header parse needs to change at all, which the first
  question answers.~~ It does not: the header names the whole key. What
  changes is how the machine's own key is recognised, which goes through
  `PublicKeyFromIdentityFile`; on `main` a hybrid machine key is listed as
  `operator`.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **A recipient set is one suite; morzer refuses a mixed set in every write path, SOPS included** (§5.2). SOPS wraps its data key to each recipient, so a mixture is as weak as its classical key, and age refuses to back one up. The migration (§5.5) is designed around there being no path across one key at a time; allowing mixtures later would reopen it. |
| 2 | `LOCKED` | **The whole set moves in one operation that commits the identity, state, sidecar and `crypto.secrets` together, resumably** (§5.5, §5.6). A crash leaves the old set or the new one. Every later step (strict mode, export, fleet row) assumes an installation is entirely one suite or entirely the other. |
| 3 | `LOCKED` | **No new encryption format: age's hybrid recipient inside SOPS and age archives, at the age version already pinned.** ML-KEM-1024 or another construction would be a private format; the existing parser registry takes a future upstream suite as a new name. |
| 4 | `ASSUMED` | **Staged files with an intent record, or generation directories with a pointer** (the source proposal's choice for maintainers). **Lean:** staged files and an intent record over the existing fixed paths (§5.9): one rename cannot cover four files and the state anyway, and the paths are baked into units and renders that a resolver would have to reach. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 5 | `ASSUMED` | **Proof of each new recovery key is a challenge the operator decrypts offline**, required before anything is staged (§5.5, step 3). It is the cheapest proof that the private half exists where it should; it is what 0076 row 4 means for this purpose. A full restore drill is recommended, reported by `doctor`, and not gating. *(Refined by decision 41.)* |
| 6 | `ASSUMED` | **The sops floor.** **Lean:** 3.13.3, the version CI's real-sops contract suite already runs and the macOS guide already names, enforced by preflight and `doctor` from P1 (warning) and required for the migration. 3.12.0 is the first with hybrid identities; supporting it means running the suite on it, which nobody does today. The source's "≥ 3.12.2" has no age reason in the changelog. Was `OPEN`; ruled by the author 2026-12-05: as leaned. It rests on what sops 3.13.3 writes for an `age1pq1` key and does with a mixed list, unmeasured on 2026-12-05 (§10); P1 measures it before any code depends on it. *(Measured the same day: sops 3.13.3 encrypts to an `age1pq1` recipient, decrypts through a hybrid identity, and accepts a mixed list without complaint; see §10 and logs/rfc-0077.md (decision 6, 2026-12-05T02:48:58Z).)* |
| 7 | `ASSUMED` | **Command and flag names.** **Lean:** `secret recipients migrate --to hybrid` for the operation; `--suite hybrid` on `generate-recovery-key` and on `init`; suite names as in 0076 row 14 in JSON output. Existing commands keep their meaning. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 8 | `ASSUMED` | **What happens to the old machine identity and state after commit, and old recovery keys** (the source's "old backup retention"). **Lean:** `.previous` files stay until the first backup to the new set has been verified, then are removed by an explicit `secret recipients migrate --finish` that `doctor` nags for; old recovery identities are the operator's, kept offline for as long as old backups are retained, and the `crypto.secrets` section records until when so `doctor` can say when they stop mattering. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decisions 49, 53, 54 and 58.)* |
| 9 | `ASSUMED` | **The `age-key` generator keeps producing X25519; hybrid is a new generator, `age-hybrid-key`, behind `min_manager_version`** (§5.4). An application reads that value, and changing its meaning under it is a breaking change to a contract this RFC does not own. *(Refined by decision 38.)* |
| 10 | `ASSUMED` | **One parser, in `agecrypt`, used by `sopsage`; the domain imports no `age` type** (§5.1). The two parsers agree today by convention (`agecrypt.go:133-136` says why that matters); with two suites they would drift. |
| 11 | `ASSUMED` | **Readers first, including authorities and vendors** (0076 row 2). P1 ships parsing, set validation, the probe and the fixed hint; no machine writes a hybrid recipient into its row, and no vendor should declare a hybrid support recipient, until the release after. *(Refined by decision 33.)* |
| 12 | `ASSUMED` | **The default for new installations** (0076 row 9). **Lean:** `init` offers hybrid from P2 and defaults to it in a later minor, once the sops floor has been enforced for a release; existing installations are never migrated by an update. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 13 | `ASSUMED` | **Archives encrypted to someone else follow that recipient's suite** (§5.7): support to the vendor's, desired state to the row's, facts to the authority's. This installation's `crypto.secrets` mode governs its own set, not theirs, but a mixture is refused everywhere. |
| 14 | `ASSUMED` | **Whether a role mismatch between the sidecar and the export blocks anything.** The recovery kind is the one fact taken from the sidecar alone (§3.3). **Lean:** the migration takes the new recovery keys from the command, not the sidecar, and `doctor` reports a recovery key whose kind is missing; no further change in this RFC. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 15 | `ASSUMED` | **The fleet row's `AgeRecipient` is bounded by suite, not by the 300 characters of `boundedText`, and a row carrying a hybrid recipient is the next fleet schema** (§5.7). The bound exists so no amount of text changes what a row is; a key has an exact length per suite, which is a tighter bound than 300 for X25519 and the only workable one for hybrid. The schema bump makes a pre-P1 authority refuse by version rather than truncate and misreport. *(Refined by decision 24.)* |
| 16 | `ASSUMED` | **`installation import` accepts a hybrid recovery identity from P1** (§3.1). Until it does, a hybrid recovery key generated anywhere is a key nothing can recover with; P2's generator is held for it. |
| 17 | `ASSUMED` | **Which suite `installation import` mints the new machine key in.** `adopt-secret-state` keeps the export's non-machine keys beside the machine key `create-identity` just minted, which is always X25519 today (§3.4). A hybrid recovery key would therefore sit in a mixed set, which row 1 refuses, and on `main` an import patched only to accept the identity fails at that step, after the machine key exists. **Lean:** the machine key is minted in the suite of the export's recipient set, from P2, the phase that generates hybrid keys. Until then, a hybrid export is refused before anything is created, naming the manager version that reads it. That refusal is what row 16 amounts to in P1. A set that mixes suites has no suite to mint in, so a mixed export is always refused before anything is created, as row 1 requires; on `main` a mixed export also fails at `adopt-secret-state` after the machine key exists. Nor is anything minted on a target that already holds a machine identity, as under `installation import --force`: `create-identity` keeps that identity (`init.go:605-607`). An identity there in the other suite from the export's set is therefore refused before anything is created, never combined with that set. Proposed by execution 2026-12-05, see logs/rfc-0077.md (decision 16, 2026-12-05T02:48:58Z); ruled by the author the same day: as leaned. *(The route for a lowering break-glass names is decision 20; a hybrid import's probe is decision 21.)* *(Refined by decisions 26, 40 and 43.)* |
| 18 | `ASSUMED` | **The fleet row schema that carries a hybrid recipient is defined, and read, in P1; P3 writes it.** `FleetSchemaVersion` is both the version a manager writes and the newest it reads (`fleet.go:692-699`). A P1 authority left at the current schema would refuse a P3 machine's row by version, exactly as a pre-P1 one does (row 15), and a per-suite read bound would only ever apply to rows nothing writes. **Lean:** P1 defines that schema with every field §5.7 gives it, and reads it under the per-suite bound while still writing the current one; P3 starts writing it. Readers stay first (row 11). Proposed by execution 2026-12-05, see logs/rfc-0077.md (decision 15, 2026-12-05T02:48:58Z, the read ceiling); ruled by the author the same day: as leaned. *(Refined by decision 23.)* |
| 19 | `ASSUMED` | **Until P3, a hybrid machine key is left out of the fleet row, never cut.** Once P1's `PublicKeyFromIdentityFile` accepts a hybrid identity, `Recipients` marks a hybrid machine key as the machine's, and the key reaches `NewFleetRow`. That function cuts it to 300 characters and appends "… [truncated]" (`attestation.go:343-390`), because row 15 bounds the write by suite only from P3. **Lean:** until a row can carry the key whole, a manager writes no `age_recipient` for a hybrid machine key, so a P1 or P2 hybrid machine publishes a signed row with no recipient rather than a cut one. Either way, `state publish` refuses the row (`state.go:199`), and carrying the key whole needs the schema of row 18. So an installation that starts hybrid in P2 takes no desired state until P3, and the docs for P2's hybrid `init` say so. Proposed by execution 2026-12-05, see logs/rfc-0077.md (decision 15, 2026-12-05T02:48:58Z, the write); ruled by the author the same day: as leaned. *(Refined by decision 24.)* |
| 20 | `ASSUMED` | **A lowering named at import replaces the target's machine identity.** §5.7 lets a classical export replace a hybrid installation once break-glass names the lowering (0076 row 8). But `create-identity` keeps the identity the target holds (`init.go:605-607`), and row 17 refuses that identity beside a set in the other suite before anything is created, so the named lowering had no route. **Lean:** with the lowering named, import moves the target's machine identity aside, in a journaled step of its own before `create-identity`, which then mints the machine key in the export's suite, so the set adopted is one suite (row 1). The identity moved aside is kept, 0400, under a name of its own, never `.previous`, which a migrated installation may still hold (row 8). It is never deleted automatically, as `create-identity` deletes none (`init.go:595-597`), and `doctor` reports it until the operator removes it. Without the lowering named, row 17's refusal stands. From P3, which adds the mode a lowering is measured against. Proposed by review 2026-12-05, see #556; ruled by the author the same day: as leaned. *(What an import stopped after the move leaves is decision 22.)* *(Refined by decisions 43 and 56.)* |
| 21 | `ASSUMED` | **A hybrid import runs the probe first.** From P2, row 17 mints a hybrid machine key for a hybrid export, but nothing on that path asks for §5.3's probe, which hybrid `init` (§5.4) and the migration (§5.5, step 1) both require, and P1's floor is a warning (row 6). sops first runs at `adopt-secret-state`, the last step: by then `write-installation` has written the record (`recovery.go:706`), `restore-secret-state` the ciphertext (`recipients.go:346-370`), and `create-identity` the machine key, which nothing compensates (`init.go:595-597`). **Lean:** `installation import` of an export whose set is hybrid, from an export or from a backup, runs the probe before anything is created, beside the recovery-key check (`recovery.go:470-485`), and refuses when it fails, naming the floor, as hybrid `init` does. A classical export imports as today, without the probe. Proposed by review 2026-12-05, see #556; ruled by the author the same day: as leaned. |
| 22 | `ASSUMED` | **An import stopped after the identity move is finished by running it again, and holds every other operation until then.** Row 20 says what the move keeps, not what an import that stops after it leaves. By then `write-installation` and `restore-secret-state` have replaced the target's record and ciphertext (`recovery.go:665-666`), so the identity moved aside opens nothing the target still runs on, and once `adopt-secret-state` runs, the state is encrypted to the new key (`recovery.go:819`). **Lean:** the move passes the point of no return (`step.go:134-152`). A failure after it compensates nothing before it, no step moves the identity back, and the import ends requiring manual intervention, which `apply`, `update` and the other operations `gateUnfinished` guards refuse to run past (`apply.go:1490-1502`); a crash, which leaves the record running, holds them the same way. `installation import --force` with the same export, the run `adopt-secret-state` already names (`recovery.go:838-839`), finishes it: the move finds no identity in the other suite at the active path and does nothing, `create-identity` mints or keeps the key in the export's suite (`init.go:605-607`), and adoption runs. The operator then clears the flag with `status --clear-intervention`. An interruption ends `interrupted`, holds nothing, and the same run finishes it. `doctor` names the moved identity, as row 20 says, and the import to run again. From P3, with row 20. Proposed by review 2026-12-05, see #556; ruled by the author the same day: as leaned. |
| 23 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E1 and E2, decision 18, entries at 2026-12-07T01:45:00Z and 01:45:10Z)* **Refines decision 18: the schema P1 reads is 8, and all it adds is a hybrid `age_recipient`.** The schema that carries a hybrid recipient is that of the release P1 ships in. That was 8, which #612 introduced and no release had shipped when P1 merged, so P1 shares its bump, as one release's fields do, and needs no read ceiling apart from `FleetSchemaVersion` (`fleet.go:38-52`). A manager that reads only 7 refuses a schema 8 row by version, as decision 15 wants. Had 8 shipped first, P1 would have defined 9, read but not written. What 8 adds for this RFC is only that `age_recipient` may hold a hybrid key, under decision 24's bound. §5.7's suite and `crypto.secrets` mode have no shape here or in RFC 0076 decision 10, nothing produces them before P3, and a row newer than its reader is refused whole (`fleet.go:865-876`), so any shape P1 froze is one P3 would have to write exactly. They travel in RFC 0076 decision 10's bump, one block for every purpose, defined with RFC 0078's. P3 writes a hybrid recipient in schema 8 and adds no other field to it, and marks a hybrid `age_recipient` as needing 8 in `fleetSchemaFields` (`fleet.go:590-633`), so a machine whose authority reads 7 keeps its row at 8 and is refused by version, never cut. *(Refined by decision 44.)* |
| 24 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E3, decision 15, entry at 2026-12-07T01:45:20Z)* **Refines decision 15: `age_recipient` has one bound, the longest suite's.** The domain cannot tell suites apart: it imports no `age` (decision 10), and a suite is never taken from a prefix of morzer's own (§5.1). So the field is bounded at `MaxAgeRecipient`, the longest recipient of any suite morzer parses, 1,959 bytes, on write and on read, where §5.7 had the write wait for P3 (`attestation.go:345-350`, `fleet.go:528`, `:945`). agecrypt's test holds the constant to every suite's longest recipient (`agecrypt/suites_test.go:302-315`). The exact shape per suite is the parser's, at `state publish`, where the key is used (`state.go:219`): an X25519 key padded with junk is refused there rather than cut at 62. The writer still leaves a hybrid key out until P3 (decision 19), because an authority reading schema 7 cuts the field at 300 (`fleet_row.go:179-183`, `:196`). |
| 25 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E4, unlisted, entry at 2026-12-07T01:45:30Z)* **Until P2, `init` refuses a recovery recipient of another suite than the machine key's.** Once P1's parser takes a hybrid key, which `age-keygen` makes by default from age 1.4 (§3.8), `init --recovery-recipient age1pq1…` would pass its check, `create-identity` would mint an X25519 machine key, and `add-recovery-recipient` would refuse the mixed set after the identity exists. `init` compares the two suites before anything is created. The machine key's is X25519, or that of an identity already at the path, which `create-identity` keeps (`init.go:249-251`, `:644-669`). A hybrid installation is P2's (decision 12), and P1 could not import one (decision 17). |
| 26 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E5, decision 17, entry at 2026-12-07T01:45:40Z)* **Refines decision 17: P1's refusal of a hybrid export names no version.** Decision 17 has it name "the manager version that reads it", and none exists while P2 is unscheduled: a version written now would be a guess that rots. P1 says a newer release of the manager imports it (`recovery.go:642-648`), and P2 names its version when it ships. *(Refined by decision 34.)* |
| 27 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E6, unlisted, entry at 2026-12-07T01:45:50Z)* **Until P3, a refused mixture names no command P1 lacks.** §5.2 refuses `secret recipients add age1pq1…` on a classical installation "with a hint naming the migration", and `secret recipients migrate` is P3's. Until then the refusal says that a set holds keys of one suite, and how to make it so: remove the other suite's keys (`agecrypt.go:253-256`); from `secret recipients add`, add a key of the suite the set already uses (`recipients.go:185-192`); from `installation import`, make the source's recipients one suite and export again (`recovery.go:636-640`). P3 adds the command to the hint. |
| 28 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E7, unlisted, entry at 2026-12-07T01:46:00Z)* **A repeated key is dropped before the set check, as 0.23 took it.** `ValidateSet` refuses a duplicate, as §5.1 and §6 specify (`agecrypt.go:246-247`). 0.23 dropped one in `ReencryptFor` and encrypted to one in `Encrypt`, so refusing it everywhere would fail a support bundle whose manifest names a key twice, or a hand-edited header, where 0.23 worked. Every caller in P1 drops a repeat first, with `agecrypt.Unique` (`agecrypt.go:269-280`) or, in `ReencryptFor`, in its own loop (`recipients.go:300-302`), so the refusal is the migration's (§5.5, step 2). |
| 29 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E9 and E10, unlisted, entries at 2026-12-07T01:46:20Z and 01:46:30Z)* **The probe round-trips one hybrid key, and is sopsage's.** It round-trips a two-value document through a throwaway hybrid identity and checks that the header names that key alone (`sopsage/probe.go:30-71`). §5.3 also has `doctor` encrypt to a mixed list and record what sops did. Nothing acts on the answer, since decision 1 refuses a mixed set whatever sops does, so the contract suite pins it once (`test/suite/contract_test.go:98-119`), and a sops that changes fails CI rather than a host's `doctor`. The probe needs sops' argv and environment, which sopsage owns, while `doctor` holds only the secret store's port. So it sits behind an optional port interface, `SOPSProber` (`ports/secrets.go:146-162`), as `ToolFloorer` does, and runs once per `doctor` run, as a warning, on both of `doctor`'s paths (`doctor.go:234`, `:243`, `:1834-1860`). It works in a private temporary directory it removes, with an identity from `agecrypt.GenerateIdentity` that is never kept. §12's "no key generation changes" means no key an installation keeps changes suite. |
| 30 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E11, E14 and E15, unlisted, entries at 2026-12-07T01:46:40Z, 02:16:35Z and 02:29:01Z)* **How a key prints in human text.** A hybrid key is 1,959 characters, and some lines carry a key whole on purpose, for an operator to copy or compare. A message that quotes input it refused abbreviates any key, as `short` and `truncateKey` do (`agecrypt.go:176-183`, `recipients.go:491`). A table, a `doctor` detail, and a hint naming keys for the operator to match use one domain helper, `DisplayKey`, which prints an X25519 key whole, as before, and abbreviates a hybrid one (`export.go:221-232`): the recipients table (`views/lists.go:266`), `doctor`'s identity check (`doctor.go:649`), and import's refusal of an identity that opens nothing (`recovery.go:675-680`). A key printed as a value to copy, as `generate-recovery-key` prints its public key on stdout and the support preview its recipients (`views/support.go:58-65`), carries it whole, and so does JSON. |
| 31 | `ASSUMED` | *(2026-12-07, from P1's build and the merge of #623; see `logs/rfc-0077.md`, E11, E16 and E17, unlisted, entries at 2026-12-07T01:46:40Z, 02:53:05Z and 02:53:06Z)* **A recipient refusal never carries a private key, and keeps age's reason otherwise.** age's parse error quotes its input whole. Input holding a private key's prefix anywhere, not only at its start, is refused as a private key, without age's error: the key file pasted whole opens with `age-keygen`'s comment, a key copied out of JSON or YAML keeps its quotes, and a recipient never holds the prefix, since bech32 has no hyphen (`agecrypt.go:157-174`). That check comes before the X25519 parser, whose error is the cause of every other refusal, so the refusal still says why, with the key in its message abbreviated (`agecrypt.go:144-154`). The hybrid parser, tried first, has its refusal discarded (`agecrypt.go:207-219`), so nothing it says reaches an error either. A malformed hybrid key still makes a cause of about 2,000 bytes, which the message does not. |
| 32 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0077.md`, E12, unlisted, entry at 2026-12-07T01:46:50Z)* **An archive's set is checked where it is read today.** §5.2 has the set check move an archive's refusal before any work, and a backup reads its recipients after its hook (`hookbackup/backup.go:370`, `:444`): moving the read would change which set a backup is encrypted to. So archives are checked by `agecrypt.Encrypt` (`agecrypt.go:59`), and a backup of a set mixed by hand fails after its hook, naming the mixture, where age already made it fail. A support bundle checks its declared recipients as one set where it reads them, before the archive is built, so its preview names a mixture (`support.go:692-700`). |
| 33 | `ASSUMED` | *(2026-12-09, from P2's build; see `logs/rfc-0077.md`, E1 and E7, decision 11, entries at 2026-12-09T09:10:00Z and 09:11:00Z)* **Refines decision 11: P1 and P2 ship in one release, 0.24.0.** Decision 11 and §12 put P2 in the release after P1's. 0.24.0, the release P1 is in, had not been cut when P2 was built, and the author ruled on 2026-12-09 that P2 merges before the cut. What readers-first protects still holds: a P2 machine writes no `age_recipient` for a hybrid key (decision 19, `fleet_row.go:179-184`), so nothing it publishes asks another manager to read one, and a 0.23 manager could not import a hybrid export after a release of P1 alone either (decision 17). The changelog's P1 entries describe the release, not the phase, so P2 rewrote the lines saying it mints no hybrid key and refuses a hybrid export (`CHANGELOG.md:105-117`, `:178-183`). |
| 34 | `ASSUMED` | *(2026-12-09, from P2's build; see `logs/rfc-0077.md`, E2, decision 26, entry at 2026-12-09T09:10:10Z)* **Refines decision 26: no release refuses an export for being hybrid.** Decision 26 has P2 name its version in P1's refusal. With P1 and P2 in one release (decision 33), P2 removes that refusal in the release that introduced it, so no message is left to name a version in. A hybrid import is still refused on a host whose sops fails the probe (decision 37), which no version fixes. The changelog says which release imports a hybrid installation (`CHANGELOG.md:178-183`). |
| 35 | `ASSUMED` | *(2026-12-09, from P2's build; see `logs/rfc-0077.md`, E3, unlisted, entry at 2026-12-09T09:10:20Z)* **`SecretStore.EnsureIdentity` takes the suite it mints in, by agecrypt's name for it.** `create-identity`, which `init` and import share, mints the machine key through the port, and the domain imports no `age` type (decision 10), so the suite crosses the port as a string that sopsage reads back as an `agecrypt.Suite` (`ports/secrets.go:89-96`, `sopsage/recipients.go:509`, `init.go:622`). An identity already at the path is kept whatever its suite, and its callers refuse one of the other suite before anything is created (decisions 36 and 17). A second optional interface beside `EnsureIdentity` would leave the port and the fakes two ways to answer one question. |
| 36 | `ASSUMED` | *(2026-12-09, from P2's build; see `logs/rfc-0077.md`, E4, unlisted, entry at 2026-12-09T09:10:30Z)* **`--suite` takes `x25519` or `hybrid`; on `init` it names the machine key's suite, and nothing else chooses it.** `generate-recovery-key` defaults to `x25519` (decision 7, `cli/secret.go:453`). On `init` an absent flag keeps decision 25's rule: the suite of an identity already at the path, else X25519. A given flag that such an identity contradicts is refused before anything is created, rather than kept under a flag that said otherwise (`init.go:687-703`). The recovery recipient is held to the machine key's suite, and a hybrid one given without the flag is refused with a hint naming `--suite hybrid`, never taken as a request for a hybrid machine key: a suite read off a key's shape is one the operator did not choose (`init.go:705-725`). The wizard asks nothing new until the default flips (decision 12); it writes its recovery key in the machine key's suite and prints the flag in the command it says is equivalent (`init_wizard.go:336-348`, `:464`). |
| 37 | `ASSUMED` | *(2026-12-09, from P2's build and #651's review; see `logs/rfc-0077.md`, E5, unlisted, entry at 2026-12-09T09:10:40Z, and the drift entry at 10:40:00Z)* **A hybrid `init` or import runs the probe before anything is created, and the wizard before it writes a recovery key.** A hybrid `init` is one whose machine key is hybrid, asked for or kept; a hybrid import is one whose export's set is (decision 21). A failed probe is refused as incompatible, exit 9, naming the step it failed at and the floor, sops 3.13.3. The probe is an optional capability of a store that writes with sops (decision 29), so a store without it has nothing to probe (`init.go:668-680`, `:731-742`, `recovery.go:468-477`, `init_wizard.go:345`). |
| 38 | `ASSUMED` | *(2026-12-09, from P2's build; see `logs/rfc-0077.md`, E6, unlisted, entry at 2026-12-09T09:10:50Z)* **Refines decision 9: `age-hybrid-key` needs `compatibility.min_manager_version` 0.24.0.** The floor is held where the secret schema's others, for `owner` and `env`, are held, so a manifest using the generator below it is refused at load, and a 0.23 manager refuses the bundle as needing a newer manager rather than as naming an unknown generator (`domain/secret.go:179`, `release/load.go:296`). It emits a hybrid identity's key line, as `age-key` emits an X25519 one (`sopsage/generate.go:56`), and `secret generate --kind age-hybrid-key` takes it, since `--kind` overrides on the machine running this manager and needs no floor (`cli/secret.go:190`). |
| 39 | `ASSUMED` | *(2026-12-09, from #651's review; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-09T10:40:10Z)* **`init`'s and import's suite checks are asked again under the deployment lock.** A command this one waited behind can have made an identity, which `create-identity` keeps: `init` would then end in a suite `--suite` did not ask for, and import adopt a mixed set after its writes. Both checks run before the lock, to refuse early, and again inside it, import's beside its check that no installation exists (`init.go:426`, `recovery.go:520-524`). Import does not run the probe again under the lock, since the probe answers for the host, not the target; `init` does, because its suite check ends in the probe (`init.go:668-680`). |
| 40 | `ASSUMED` | *(2026-12-09, from #651's review; see `logs/rfc-0077.md`, decision 17, entry at 2026-12-09T10:40:20Z)* **Refines decision 17: import refuses a machine identity it cannot read, before anything is created.** Decision 17 has `create-identity` keep the identity it finds, and import took one it could not read as none: `create-identity` passed over it because the file exists, and adoption failed on it after the record and the ciphertext were written. Only an absent identity is minted in the export's suite; one that is present and unreadable is refused, naming its path (`recovery.go:663-674`). |
| 41 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, decision 5 and unlisted, entries at 2026-12-09T15:37:21Z and 20:48:24Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 5: the recovery challenge is derived, so a dry run prints it and stores nothing.** §5.5 step 3 prints "a random challenge" in the plan and takes the answer in a second run, without saying where the challenge waits between the two, and no dry run here writes. The answer is an HMAC-SHA256 keyed by the machine identity's key lines, over the installation id and the recovery key, as 24 base32 characters in groups of four, so the same command prints the same challenge every time (`sopsage/migrate.go:97-119`). `--dry-run` prints each one ASCII-armored, encrypted to its recovery key, in the summary and the JSON report, so `age -d -i` on the offline host decrypts a pasted block. `--recovery-answer` takes the answers in the order of `--recovery`, compared in constant time, ignoring case, spaces and hyphens (`secret_migrate.go:367-417`). Whoever reads the machine identity can compute an answer, and that is root on the host, who could skip the check anyway, so the proof decision 5 asks for is unchanged. The derivation was ruled by the author on 2026-12-09, before the build, as leaned. |
| 42 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entries at 2026-12-09T15:37:31Z and 20:48:14Z; recorded as proposed on the author's ruling, 2026-12-10)* **A migration refuses, before it journals anything, what it could not finish.** Beyond step 2's checks of the new set, `secret recipients migrate` refuses: `--to` other than `hybrid`, since nothing moves the state back; a set already hybrid, an installation made with `init --suite hybrid` included; a migration that did not finish, which `--resume` finishes; no backup target, no backup engine, or no release installed, since step 8 and `--finish` both need a backup to the new keys; and a key given twice, which decision 28 leaves to the migration (`secret_migrate.go:251-298`, `:329-363`). Without a backup target a migration could never finish, and would leave the old machine identity, which opens the old state, on the host for good. The refusal names `morzer backup target add`, and a local `file://` target is enough. The backup target's refusal was ruled by the author on 2026-12-09, before the build, as leaned. |
| 43 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entries at 2026-12-09T15:37:41Z and 2026-12-10T13:20:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 20: a lowering is named with `installation import --lower-floor secrets`, of the floor or of the machine key's suite.** Decision 20 and RFC 0076 decision 8 have the operator name the lowering on the command without saying how, and no break-glass existed. `--lower-floor secrets` names the purpose it lowers, and any other value is refused (`recovery.go:402-404`). Import replaces an installation, so it is not the routine command RFC 0076 §5.3 forbids such a flag on. The flag lets an export whose secrets floor is below the target's replace it (`recovery.go:685-702`). It also lets `move-identity-aside` take a machine identity of another suite than the export's at any floor, since a classical key over a hybrid one is a lowering whatever the mode says: a P2 hybrid installation, which records no floor, replaced by a classical export, is one (`recovery.go:744-752`, `:848-888`). Without the flag both refusals stand, and decision 17's names the flag. The move is a journaled step, and the flag is journaled with the import (`recovery.go:629-630`). The lowering shows in the fleet row from RFC 0076 decision 10's bump, not before; until then the journal and the attestation (decision 56) are where it shows. The flag was ruled by the author on 2026-12-09, before the build, as leaned. *(Refined by decision 57.)* |
| 44 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-09T16:24:08Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 23: an `age_recipient` needs schema 8 by its length, never by its suite.** Decision 23 marks "a hybrid `age_recipient`" as needing 8 in `fleetSchemaFields`, but the domain cannot tell suites apart (decisions 10 and 24). What schema 7 cannot carry is a recipient longer than the 300 bytes it bounds the field to (`MaxAttestedText`, `attestation.go:343`). Every hybrid key is longer and no X25519 key is, so the entry needs 8 for an `age_recipient` longer than that, and judges nothing by prefix (`fleet.go:636-644`). |
| 45 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-09T16:24:18Z; recorded as proposed on the author's ruling, 2026-12-10)* **`sync status` and `doctor` judge the row's schema with the machine's age recipient, as publish writes it.** `fleetSchemaFields` holds only while every field that needs its schema comes from the installation, and `age_recipient` comes from the secret store: a hybrid machine whose authority reads 7 would be told its row is in 7 while publish writes 8. `FleetRowSchema` takes the recipient beside the installation (`fleet.go:704-712`), and both callers pass the one publish writes (`doctor.go:1110`, `sync.go:963`). |
| 46 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-09T20:47:24Z; recorded as proposed on the author's ruling, 2026-12-10)* **The migration holds the `secrets` lock from its first step to its last.** §5.5 holds it for the whole operation, but no operation took it: each write of the store takes it for itself and lets it go, so steps calling the store one by one would let a `secret set` land between staging and commit. The store takes it once, in `BeginMigration`, and hands back a migration whose writes do not take it again, released when the operation ends. The deployment lock is taken first (`sopsage/migrate.go:85-92`). |
| 47 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-09T20:47:34Z, and decision 2's close-out at 22:05:33Z; recorded as proposed on the author's ruling, 2026-12-10)* **The intent record is `secrets.migrate.json` beside the secret state, and holds every write and every operation until the commit finishes.** §5.5 step 7 writes one and §5.6 has everything else refuse while it exists, without saying where it lives or what refuses. It names the identity, the state and the sidecar, each with its SHA-256 before and after (`sopsage/migrate.go:39`, `:48-59`, `:367-395`). Every write the store makes refuses while it exists (`sopsage.go:129-139`), which reaches `secret set`, `secret edit` and `secret recipients`, the writes that run outside an engine operation. Every operation that checks for unfinished ones refuses too, naming `--resume`, since the commit's record may say only that it failed (`apply.go:1551-1575`). |
| 48 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-09T20:47:44Z; recorded as proposed on the author's ruling, 2026-12-10)* **`secret recipients migrate --resume` moves to the keys the interrupted run journaled.** §5.6 resumes a migration without saying how the run that resumes knows the keys of the run it resumes. As `installation rotate-signing-key` does, the operation journals its public keys as flags, and `--resume` reads them from the record and takes none on the command (`secret_migrate.go:245-249`). The recovery answers are asked again only when the run it resumes had not proved them, and are never journaled (`secret_migrate.go:367-377`). |
| 49 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, decision 8, entries at 2026-12-09T20:47:54Z, 23:36:20Z and 2026-12-10T08:56:07Z, the last on what `doctor` says of old backups; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 8: `crypto.secrets` holds `mode`, `since` and `recovery_proved`, and no end date.** Decision 8 has the section record until when the old recovery identities matter. What makes one matter is a retained backup encrypted to it, which is every backup taken before the migration, and that date is `since`. A stored end date would copy the retention policy, and go stale when the policy changes or a backup is pruned (`crypto.go:36-48`). `doctor`'s `secrets.migration` counts the retained backups taken before `since` and says the new keys do not open them. It names no old key: each backup was encrypted to the set of its day, which may predate a rotation (`doctor_crypto.go:79-92`). With no backup engine it warns that it cannot list the backups. |
| 50 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entries at 2026-12-09T20:48:04Z and 22:05:33Z; recorded as proposed on the author's ruling, 2026-12-10)* **The migration's verify renders both states and compares them file by file.** §5.5 step 6 renders "to a private scratch directory" without saying what renders. The current and the staged state are each rendered through their own identity, with the installed release's secret schema, into a scratch directory under the run directory, and the renders are removed by overwriting (`secret_migrate.go:549-556`, `sopsage/migrate.go:261-303`). Two renders count as equal only when both fail alike on a required secret left unset, which is `apply`'s to report; any other failure fails the check, since nothing was compared. |
| 51 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entries at 2026-12-09T21:06:29Z and 22:05:33Z, and decision 2's close-out at 22:05:33Z; recorded as proposed on the author's ruling, 2026-12-10)* **Past the commit, the migration's backup and fleet row continue past a failure, and a resume takes the backup again.** §5.6 resumes a committed migration's backup and row, but the engine holds any failure past a point of no return for a person, and such a record cannot be resumed (`engine.go:415-418`, `:604`). Those steps continue past a failure: the migration has done its own work, the summary names a backup that failed with `morzer backup` as the remedy, and the fleet timer publishes the row again (`secret_migrate.go:610-648`). The commit step passes no point of no return either, so a commit that failed stays resumable by the intent record (`secret_migrate.go:560-568`). A resume takes the backup again, since the reference its verify and push read is not journaled, unless the run it resumes took it whole. A migration whose backup failed is not finished until a backup to the new keys verifies (decision 53). |
| 52 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entries at 2026-12-09T22:49:33Z and 23:36:20Z; recorded as proposed on the author's ruling, 2026-12-10)* **`--finish` is a flag of `secret recipients migrate`, journaled as `secret-migrate-finish`, and `doctor` reports a migration as `secrets.migration`.** The RFC names the flag and the nag, not their shape. `--finish` refuses the flags that start a migration, and is an operation type of its own, so history tells the removal of the old keys from the move (`operation.go:76`, `secret_migrate_finish.go:38-60`). With `--resume` it finishes a `--finish` that stopped, even one killed outright, under that run's record, and closes the record when nothing is left. Without it, an installation with nothing left succeeds and says so. `secrets.migration` fails while a commit's intent exists, naming `--resume`. It warns while `.previous` files remain, naming `--finish`, or `morzer backup` first when no backup since the migration counts (decision 53). Otherwise it counts the retained backups that predate the migration (decision 49) (`doctor_crypto.go:40-94`). |
| 53 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, decision 8, entries at 2026-12-09T22:49:33Z, 2026-12-10T08:56:07Z, the first of three, and 10:06:10Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 8: which backup lets `--finish` remove the old files.** Nothing records that a backup was verified, so `--finish` verifies one itself, through the backup engine's `Verify`, and refuses with `morzer backup` as the remedy when none qualifies. It is the newest local backup taken at or after `crypto.secrets.since` that carries the installation export: `morzer backup --component database` leaves the export out, and a backup without it holds no secret state to recover from. `since` is kept to the second, so a backup in that second may predate the commit; there, only the backup the migration took after its commit counts (`secret_migrate_finish.go:176-213`). |
| 54 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, decision 8, entries at 2026-12-09T23:36:20Z and 2026-12-10T08:56:07Z, the second of three; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 8: `--finish` removes only regular files at the `.previous` paths, and overwrites each first.** A `.previous` path that is not a regular file was not written by a commit, so it is refused rather than listed for a removal that would recurse into a directory (`sopsage/migrate.go:523-541`). The old identity is a private key, so each file is made writable and overwritten before it is removed. One that could not be overwritten is kept and named, so another run finishes it: a user installation's identity is `0400`, which its owner could not open for writing (`atomicfs.go:791-814`, `sopsage/migrate.go:545-566`). The removal runs under the `secrets` lock and refuses while a commit's intent exists. |
| 55 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-10T12:45:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **The export's `api_version` stays.** RFC 0076 §5.3 and this RFC's contract list bump it so an older manager refuses the floor. The export carries the installation record whole, at the schema this manager reads, 30 since the `crypto` section (`recovery.go:154`, `installation.go:159`). Export validation refuses a newer installation schema (`installation.go:1327`), so a 0.24 manager, which reads 29, already refuses every export this release writes. A second refusal by `api_version` would refuse nothing more, and give exports a version list of their own beside the one manifests share. The installation's refusal is returned as itself, exit 9 with its hint, where it was listed as a field of an invalid manifest (`export.go:146-154`). Each recipient also carries its suite, display only, which an older manager reads past (`recovery.go:265`). |
| 56 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-10T13:20:10Z; recorded as proposed on the author's ruling, 2026-12-10)* **An import that names a lowering writes an attestation.** The ruling on decision 43 has the lowering "journaled and attested with the import", but import wrote no attestation: the operations that do are `apply`, backup, config, rollback, rotation, task, `update` and the migration. The attestation follows the flag, not what the import found: an import with `--lower-floor` writes one whatever its outcome, even when the export's floor and suite were not lower and nothing moved, and its steps say whether the identity moved. An import without the flag writes none, as before (`recovery.go:560-562`). |
| 57 | `ASSUMED` | *(2026-12-10, from #686; see `logs/rfc-0077.md`, unlisted, entry at 2026-12-10T17:40:33Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 43: an import's `--dry-run` names what a named lowering does: the floor it lowers, the identity of another suite it moves aside, or both.** The dry run named only a lowered floor, so a classical export over a hybrid identity that no `crypto` section records, at the same floor, read as an import that moved nothing (`internal/lifecycle/ops/recovery.go:688`, `test/suite/import_lowering_test.go:129`). |
| 58 | `ASSUMED` | *(2026-12-10, from #686 and its review; see `logs/rfc-0077.md`, decision 8, entry at 2026-12-10T17:40:40Z, and the note after review; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 8: after an import lowers the floor over a migration's `.previous` files, `secrets.migration` warns while they remain and names their removal by hand; `--finish` finishes only a migration the installation records.** P3's lowering let an import replace a migrated record with one that records no migration, and the check then reported none with the files still kept, the silence decision 8 rules out. `--finish` refuses there, since it reads the record (`internal/lifecycle/ops/doctor_crypto.go:78`, `internal/lifecycle/ops/secret_migrate_finish.go:150`, `test/suite/import_lowering_test.go:120-123`). The check lists the kept files, reads the intent, then reads the installation again before that advice, the order a commit reverses. |

## 12. Phasing

- **P1 — readers and refusals (G2).** One parser with both suites; `ValidateSet`
  everywhere; `PublicKeyFromIdentityFile` accepts a hybrid identity, so
  `doctor` takes a hybrid machine key and `installation import` a hybrid
  recovery key, refusing a hybrid export before anything is created until P2,
  and a mixed one always (row 17); the fleet row schema that carries a hybrid recipient, defined and
  read but not written, with `AgeRecipient` under its per-suite bound
  (row 18); a hybrid machine key left out of the row rather than cut
  (row 19); the probe and the floor (warning only) in `doctor` and
  preflight; the fixed hints; §6's contract suite pinning what sops 3.13.3
  was measured to do (§10). No key generation changes. A
  P1 manager can be an authority for, and a support-bundle writer to, hybrid
  recipients. Ships in the same release as 0078 P1 if both are ready.
- **P2 — new keys (G4 for new installations).** `--suite hybrid` on
  `generate-recovery-key` and `init`; `age-hybrid-key`; `installation import`
  mints the machine key in the suite of the export's set (row 17), after
  the probe for a hybrid export (row 21). An
  installation that starts hybrid takes no desired state until P3 (row 19).
  In the release after P1.
- **P3 — the migration (G4, G5 per installation).** §5.5–§5.6, the
  `crypto.secrets` section and its schema bump, the export bump, the fleet
  row written at the schema P1 defined, with the recipient whole (rows 18
  and 19), `--finish`, and the lowering named at import (rows 20 and 22). Opt-in,
  one installation at a time.
- **P4 — the default flips** for new installations, as a release decision
  (row 12).
- **P5 — legacy retirement (G6).** The legacy-restore runbook; `doctor`
  warns when a retained legacy identity passes the date the operator set.
