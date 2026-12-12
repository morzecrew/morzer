# RFC 0078 — Post-quantum signatures beside minisign for releases, updates and attestations

- **Status:** 📝 Draft — design ruled; P1, P2 and P3 shipped, P4–P5
  **not scheduled**. Proposed 2026-12-05
  and ruled by the author the same day: rows 5–8, 10 and 12–16, each its lean,
  row 7 resting on a library review and a signing tool not yet confirmed
  (§10). Rows 1–4 are `LOCKED`. Row 14's minisign half shipped in #555 and
  the signature half of row 20 in #558, ahead of P1, which shipped in #626.
  Decisions 21 to 38 record what those builds and #626's review added, from
  [logs/rfc-0078.md](../logs/rfc-0078.md), accepted by the author in #631.
  P2, the manager's root, shipped in #648; decisions 39 to 42 record its
  build, accepted by the author in #675. P3's release half shipped in #683,
  #685 and #687. Decisions 43 to 55 record P3's plan and that build, from the
  same log, accepted by the author in #690, who ruled 43 to 45 on
  2026-12-10, as leaned. P3's readers and authority shipped in #689, #691
  and #692, with the publish guard in #688; decisions 56 to 68 record that
  build, from the same log, accepted by the author in #694. The root was
  replaced before 0.25.0 (#695), and P3's machine key shipped in #698;
  decisions 69 to 87 record both, from the same log, accepted by the author
  in #705. P3's statements shipped in #708, which ends P3, with #706 and
  #707 beside it; decisions 88 to 98 record them, from the same log,
  [logs/rotation-abandon.md](../logs/rotation-abandon.md) and
  [logs/repair-retires-key.md](../logs/repair-retires-key.md), accepted by
  the author in #730. Decision 99 records #731, from the same log, accepted
  by the author in #733. Decisions 100 to 102 record #734, the readers
  of a schema 10 row, from
  [logs/fleet-row-identity.md](../logs/fleet-row-identity.md), accepted
  by the author in #740.
- **Scope:** Adds ML-DSA signatures **beside** every minisign signature morzer
  makes or checks, without replacing minisign, `SHA256SUMS`, the verifier
  chain, the update engine, the channel index or the machine's key lifecycle:
  a typed key and signature-set representation next to the minisign-shaped
  ports; an ML-DSA adapter on Go's `crypto/mldsa`; one small detached
  signature file beside each signed artifact, carrying standard signatures
  over the bytes minisign already signs, or, inside a product bundle, whose
  checksum list must be complete, a second listed manifest and its signature
  file; a post-quantum root for the manager's
  own releases provisioned out of band; and per-purpose modes
  ([0076](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in.md)
  §5.2) under which a missing post-quantum signature is a refusal. Covers
  manager releases and `self-update`, vendor releases and the channel index,
  machine statements (attestations, fleet rows, facts, support bundles), and
  desired state. **Contract changes:** a new file beside each signed artifact,
  and two listed files inside a bundle;
  typed keys in `release trust`, the fleet roster (schema 2), `sync.authority`
  and the installation's signing record (an installation schema bump);
  attestation predicate v5; the `go` directive raised to 1.27.
  **Out of scope:** encryption (0077); a second update engine; COSE, JWS or
  X.509; changing the order in which a product bundle is extracted and
  verified (§8); signing a backup's manifest, which is a gap today with Ed25519
  too (row 16); and any signing infrastructure outside this repository.
- **Related:** [`internal/ports/signer.go`](../internal/ports/signer.go);
  [`internal/ports/source.go`](../internal/ports/source.go) (`Verifier`,
  `SignatureReporter`, `KeyChecker`, `Expectation`);
  [`internal/adapters/sign/minisign/`](../internal/adapters/sign/minisign/);
  [`internal/adapters/verify/minisign/minisign.go`](../internal/adapters/verify/minisign/minisign.go);
  [`internal/adapters/verify/chain.go`](../internal/adapters/verify/chain.go);
  [`internal/adapters/managerfeed/signed/signed.go`](../internal/adapters/managerfeed/signed/signed.go);
  [`internal/lifecycle/ops/self_update.go`](../internal/lifecycle/ops/self_update.go);
  [`trust.go`](../internal/lifecycle/ops/trust.go); [`channel_index.go`](../internal/lifecycle/ops/channel_index.go);
  [`attest_verify.go`](../internal/lifecycle/ops/attest_verify.go);
  [`rotate.go`](../internal/lifecycle/ops/rotate.go); [`state.go`](../internal/lifecycle/ops/state.go);
  [`sync.go`](../internal/lifecycle/ops/sync.go); [`fleet_list.go`](../internal/lifecycle/ops/fleet_list.go);
  [`internal/domain/signing.go`](../internal/domain/signing.go);
  [`internal/domain/fleet_roster.go`](../internal/domain/fleet_roster.go);
  [`install.sh`](../install.sh); [`.github/workflows/release.yaml`](../.github/workflows/release.yaml);
  [`.goreleaser.yaml`](../.goreleaser.yaml);
  [0004](0004-distribution-and-verification.md) (minisign over cosign,
  decision 7; the manager never signs releases, decision 8);
  [0022](0022-bootstrapping-the-manager.md); [0025](0025-attesting-an-installation.md);
  [0026](0026-fleet-as-a-read-model.md); [0028](0028-the-machines-signing-identity.md);
  [0037](0037-freshness-of-a-signed-release.md); [0046](0046-updating-the-manager-itself.md);
  [0052](0052-trusting-a-releases-key-on-first-use.md);
  [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md);
  [0076](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in.md);
  [0077](0077-secret-state-and-recovery-keys-on-hybrid-post-quantum-age-recipients.md).
  Standards: [FIPS 204](https://csrc.nist.gov/pubs/fips/204/final),
  [FIPS 205](https://csrc.nist.gov/pubs/fips/205/final),
  [RFC 9964](https://www.rfc-editor.org/rfc/rfc9964.html),
  [Go 1.27 release notes](https://go.dev/doc/go1.27).
- **Origin:** M2, "post-quantum release, update, and attestation trust", from
  the Morze cryptographic resilience program's proposals of 2026-12-04,
  written against commit `cf4811b`. None of the files it cites changed
  between that commit and this one; §3.10 lists where its claims did not hold.

---

## 1. Summary

Every signature morzer makes or checks is minisign Ed25519, through a library
that knows no other algorithm. This RFC adds ML-DSA beside it and changes
nothing an existing client verifies: every `.minisig` stays, over the bytes it
covers now. The post-quantum signatures travel in a sibling `<file>.sigs`
that old clients never fetch, or, inside a product bundle, whose checksum
verifier refuses any file its list omits, in a second manifest and its
signature that `SHA256SUMS` lists (row 8 names them). New clients verify them
when present, and once a purpose's mode says `required`, refuse an artifact
without them, whatever its minisign signature says. Both must verify; neither
substitutes for the other.

The order is the one 0076 fixes. P1 teaches every reader typed keys and the
new files, on Go's `crypto/mldsa`. P2 provisions a post-quantum root for the
manager's own releases, out of band, while the minisign root is still trusted.
P3 publishes dual signatures everywhere morzer signs: its release CI, a
`release sign` command for vendors, and the machine and authority keys. P4
lets each purpose's owner require the new signature. P5 adds an independent
hash-based root where a library and custody exist for it.

## 2. Motivation

0076 §2 has the threat: a signature is forged once a quantum computer exists,
so the post-quantum root has to be in place, and learned through a channel the
attacker could not already forge, before then. What is specific here:

- **One key lets anyone replace the manager.** `self-update` installs any
  release whose `SHA256SUMS` verifies against the single key embedded in the
  binary (`signed.go:33-39`, `:167-196`), and nothing replaces it, by design
  (`:5-10`). Whoever can forge Ed25519 under that key owns every machine that
  self-updates.
- **The vendor's key gates unattended updates.** `auto_apply` and
  `sync.allow_release` both require a signature (`installation.go:1437-1438`,
  `:1452-1456`), and the channel index that holds back a frozen channel is
  verified with the same keys (`channel_index.go:303-309`).
- **Fleet rows and desired state are the control plane.** An authority trusts
  a row through the roster's key (`fleet_list.go:734-775`), and a machine
  applies a desired-state document because it verifies against the one
  authority key it pins (`sync.go:554-563`, `domain/sync.go:35-36`).
- **The old signatures do not get worse; their meaning does.** An attestation
  signed today stays a valid Ed25519 signature. Once Ed25519 can be forged, a
  valid signature no longer distinguishes it from one made last week, and only
  an independent record (a checkpoint, a transparency log) can say which.

## 3. Current state

### 3.1 Ports

The machine-identity ports are minisign-shaped (`ports/signer.go`): `Signer`
(`:22-52`, "minisign's, in prehashed mode", `:44`), `SigningKeyRotator`
(`:64-76`, stage, activate, discard), `PublicSigningKey{Line, KeyID}` (`:80`,
"as minisign's -P flag accepts it"), `Signature{Encoded, KeyID}` (`:91`, a whole
`.minisig`), `SignatureChecker.Check(data, signature, publicKey string) bool`
(`:107-116`) and `CommentChecker` (`:127-129`). The release ports are in
`ports/source.go`: `Verifier` (`:266`), `KeyChecker` (`:280`),
`SignatureReporter.VerifySigned → keyID string` (`:292-295`),
`ShippedKeyReader` (`:304`), the file names `SHA256SUMS`,
`SHA256SUMS.minisig`, `minisign.pub` (`:329-344`) and `Expectation{Digest,
SignaturePath, PublicKeys []string, Required, Authoring}` (`:348-371`). Keys
are strings and key ids are minisign's eight bytes, computed in three places
(`sign/minisign/keyfile.go:177`, `verify/minisign/minisign.go:279`,
`domain/sync.go:718`).

### 3.2 Verifying a product release

`release verify`, `update` and `fetch` run `verify.NewChain(checksum.New(),
minisign.New())` (`cli/root.go:1163`). The chain runs every member, stops at
the first refusal and refuses when empty (`chain.go:65-90`). The minisign
verifier has no opinion without keys unless a signature is required
(`verify/minisign/minisign.go:66-131`), and tries each trusted key against
`SHA256SUMS` (`:135-157`) — reading the signature and `SHA256SUMS` with no size
bound, as the checksum verifier does (`checksum.go:101`). The checksum
verifier also requires the list to be **complete**: a file in the bundle that
`SHA256SUMS` does not name is refused, fail-closed, and only `SHA256SUMS` and
`SHA256SUMS.minisig` are exempt by name (`checksum.go:158-224`). A product bundle is
**extracted before its signature is verified**; the extraction limits are the
only defence against a hostile archive until then (`atomicfs/copy.go:76-83`).

Trust: `policy.signing_keys` and `policy.require_signature`
(`installation.go:815`, `:830`); `release trust add/remove` refuses to remove
the last key while a signature is required (`trust.go:119-127`); a key shipped
in the first release is trusted on first use and makes signatures required
(RFC 0052; `shipped_key.go:53-75`, `init.go:877-882`).

The signed channel index (RFC 0037) is `index.json` plus `index.json.minisig`
(`domain/channel_index.go:22-23`), schema 1 — any other schema is refused, while
unknown fields are ignored (`json.Unmarshal`, `:86-94`) —
accepted when **any key in `policy.signing_keys`** verifies it
(`channel_index.go:303-309`), then held to a strictly rising sequence, an equal
sequence only with an equal digest (`:311-336`). Its OCI layer is bounded at
64 KiB (`source/oci/index.go:31`). Version floors are separate:
`refuseOlderThanInstalled` with a journaled `--allow-older`
(`update.go:49-52`, `:192`) and per-channel marks (`channel_marks.go:79-91`).

### 3.3 Verifying a manager release

`managerfeed/signed` embeds one key, id `6244CB37DB91DD52`
(`signed.go:33-39`, `morzer.pub`), which no flag, setting or environment
variable replaces (`:5-10`, `:62-67`). It reads `SHA256SUMS` up to 1 MiB, the
signature up to 64 KiB and the archive up to 256 MiB (`:47-51`), verifies
before it extracts (`:110-163`), and parses the unverified `SHA256SUMS` only to
name a version (`:72-107`). `self-update` refuses an older target
(`self_update.go:128-134`), runs the staged binary only after verification
(`:175-182`), holds every installation's lock (`:222`, `:333`) and journals
(`:268-274`). No highest-seen manager release is persisted; a downgrade is a
re-run of `install.sh` (RFC 0046's scope).

`install.sh` embeds the same key (`:34-35`), checks the checksum, then the
signature with `minisign -Vm` (`:521-531`) before extracting (`:538`). Without
minisign on `PATH` it **warns and continues** (`:510-513`) unless
`--require-signature` (`:449-450`); `--no-verify-signature` skips it
(`:508-509`). There is no environment variable that requires a signature
(`:79`, `:87-88`). The repository's GitHub Action pins minisign 0.12 by digest
and passes `--require-signature` (`actions/setup/setup.sh:22-23`, `:54`,
`:61-62`).

### 3.4 Release CI

A `v*` tag on `main` (`release.yaml:8-10`, `:44-45`) runs goreleaser with the
secret `MINISIGN_SECRET_KEY` written to a 077-umask file (`:67-80`); goreleaser
signs `SHA256SUMS` with `minisign -S … -t "morzer {{ .Version }}"`
(`.goreleaser.yaml:76-93`) and leaves the release as a draft, published by hand
(`:132`, `:140`). The job has no `environment:`, so no approval gate is visible
in the workflow; repository-side protection is not visible from the code.
No passphrase is supplied, so the key is stored unencrypted.

### 3.5 The machine's key, and the other keys the same adapter holds

One Ed25519 key per installation at `<etc>/signing/identity.key`, 0400
(`paths.go:148-149`, `sign/minisign/minisign.go:25`), in a minisign secret-key
file morzer encodes itself (`keyfile.go:42-61`, `:87-140`). Rotation is an
engine operation — `stage-signing-key` (compensated by discarding),
`record-signing-key`, `activate-signing-key` (`rotate.go:199-277`) — and a
retired key moves into `Signing.PreviousKeys` with a reason
(`installation.go:165-215`, `signing.go:34-54`). It signs attestations
(`attest.go:190-229`), fleet rows (`fleet_publish.go:386-398`), facts
(`facts.go:276-290`) and support archives, over their ciphertext
(`support.go:595-631`).

The same `sign/minisign` adapter also holds the **vendor's** key for `release
index` (`cli/release_index.go:91`) and the **authority's** key for `state key
generate` and `state publish` (`cli/state.go:47-74`, `:135`). Vendors sign
`SHA256SUMS` themselves with the minisign CLI (`release_build.go:209-240`,
`release_pack.go:112-114`).

### 3.6 Verifying machine statements

- **Attestations:** current key, then each previous key (`domain/attest_verify.go:82-110`),
  then chain continuity (`:135`); the statement and its `.minisig` are read
  with no bound (`ops/attest_verify.go:118`, `:216`). Predicate types v1–v4 are
  readable (`domain/attestation.go:45-52`, `:70`); a statement embeds its
  signing key and previous keys (`:321-322`).
- **Fleet rows:** checked against the roster's key for that installation, and
  only otherwise against the row's own key, as `signed-by-another-key`
  (`fleet_list.go:734-775`). The row's `SigningKey` passes through the
  300-character `boundedText` (`fleet.go:500`, `:754`).
- **Support bundles:** `support inspect` bounds the signature at 64 KiB
  (`support_inspect.go:359`) and verifies **before** decrypting (`:240-249`),
  against `--key`, then the installation's keys, never the key the archive
  names (`:511-591`).
- **Desired state and facts:** the machine verifies the document's signature
  and its trusted comment against `sync.authority`, a single key
  (`domain/sync.go:35-36`), before decrypting (`ops/sync.go:554-569`); facts
  need an exact comment (`ops/state.go:636-637`). These two are the only
  trusted comments read back as signed metadata; attestation, fleet, support,
  channel-index and release comments are written and never read.

### 3.7 Where Ed25519's shape is hard-coded

`keyfile.go:59-67` (a 42-byte public key, `Ed`), `fleet_roster.go:214-230`
(`minisignPublicKeyBytes = 42`), `domain/sync.go:716-723` (`MinisignKeyID`:
42 bytes, `E`, `d`), and go-minisign itself, whose `Verify` refuses any key
whose algorithm is not `Ed`. The roster is schema 1 with one minisign key per
entry (`fleet_roster.go:39`, `:50-75`).

### 3.8 Upstream, at the versions in this checkout

- **go-minisign** (`go.mod:16`): Ed25519 only.
- **Go 1.27** adds `crypto/mldsa`, "the post-quantum ML-DSA signature scheme
  specified in FIPS 204" (release notes, read 2026-12-05); the notes do not
  mention SLH-DSA, and the 1.27.4 toolchain here has no SLH-DSA package. Its
  API: `MLDSA44/65/87`, `GenerateKey`, `NewPrivateKey(params, seed)`,
  `NewPublicKey`, `Sign`, `SignDeterministic`, `Verify` with
  `Options.Context` up to 255 bytes. It "is unavailable if using the FIPS
  140-3 Go Cryptographic Module v1.0.0" (package doc). **morzer's `go`
  directive is 1.26.0** (`go.mod:3`), CI tests that floor deliberately
  (`ci.yml:205-210`: "Testing only the latest toolchain silently raises the
  floor for everyone else"), and release builds use it (`release.yaml:61`).
  Using `crypto/mldsa` raises the floor.
- **golang.org/x/crypto v0.59.0** (`go.mod:28`): neither ML-DSA nor SLH-DSA.
- **cloudflare/circl v1.6.3** is in the module graph, indirect, through
  go-git's OpenPGP dependency (`go.mod:52`); morzer imports none of it. It has
  `sign/mldsa` (44, 65, 87) and `sign/slhdsa`, "compliant with FIPS 205",
  including SHA2-256s.
- **Measured** (Go 1.27.4, circl v1.6.3): ML-DSA-65 public key 1,952 bytes,
  signature 3,309; ML-DSA-87 2,592 and 4,627; SLH-DSA-SHA2-256s 64 and 29,792,
  about 460 ms to sign and under 1 ms to verify on this machine. A signature
  made with one context string fails under another.
- **Standards:** FIPS 204 and 205 are final, published 2024-08-13; FIPS 204
  carries a 2026-07-31 planning note that "several minor issues … will be
  corrected in a future update/revision" (CSRC, read 2026-12-05). RFC 9964
  (ML-DSA for JOSE and COSE) is Standards Track, May 2026; RFC 9881 (ML-DSA in
  X.509) Standards Track, October 2025 (RFC Editor, read 2026-12-05).

### 3.9 Anti-rollback state that exists

`channel-indexes.json` (sequence and digest per channel), `channel-marks.json`,
the sync watermark per authority key id (`domain/sync.go:50-53`), the
installed-version floor, and `self-update`'s forward-only rule against the
running binary. Older managers refuse newer installation state, fleet rows,
rosters and backup manifests by schema, and a channel index of any schema but 1 (`installation.go:1288-1293`,
`fleet.go:695-697`, `fleet_roster.go:133-136`, `channel_index.go:92-94`,
`hookbackup/backup.go:1325`). Nothing records a floor on signature algorithms.

### 3.10 Where the source proposal did not hold

- **"`verify/chain.go`: `SignatureReporter` returns one key string."** True;
  the port lives in `ports/source.go`, not `signer.go`.
- **"Verify manifest and all file digests before extraction."** True of the
  manager feed and `install.sh`; **not** of product bundles, which are
  extracted first (§3.2). A post-quantum signature does not change that
  order, and this RFC does not (§8).
- **"Existing 64KiB signature limit."** Only the manager feed, `support
  inspect` and the OCI index layer have one; the product verifier and
  attestation verify read signatures with no bound at all (§3.2, §3.6).
- **"`self_update.go` … enforce security epoch for rollback."** `self-update`
  already refuses to move backwards (`self_update.go:128-134`); a manager
  downgrade goes through `install.sh`, which is where a floor would have to
  bite.
- **"`channel_index.go` … per-channel floors; app rollback may lower version
  floor."** The index is verified with the vendor's release keys, not a key
  of its own, and the floor is a sequence per channel; `--allow-older` lowers
  the installed-version floor, not the sequence.
- **"Keep legacy `Signer`, `SignatureChecker` and `PublicSigningKey`."** Agreed;
  but the same minisign adapter is also the vendor's index signer and the
  authority's signer (§3.5), so "machine signing identity" is not the only
  thing behind those ports.
- **"Keep `SHA256SUMS` and `.minisig` byte-identical for old clients."**
  Not possible inside a bundle: the completeness rule (§3.2) means any new
  signature file must be listed, so `SHA256SUMS` gains lines. Its format and
  its signature's meaning are what stay (§5.2).
- **Not in the proposal:** the 42-byte hard-codes (§3.7); the fleet row's
  300-character bound on `SigningKey`, which an ML-DSA-65 key (2,604
  characters in base64) cannot fit; desired state and facts as the only
  signed trusted comments; `sync.authority` holding one key; the `go` 1.26.0
  floor that CI tests on purpose; and that release CI has no approval gate in
  the workflow.
- **Confirmed as written:** the chain is a conjunction and refuses empty; the
  manager key is hard-coded, bounded and verified before unpack;
  `self-update` verifies before executing, locks and journals; `trust`
  refuses removing the last key; attestation verification walks current then
  retired keys; `install.sh` skips the signature without minisign unless
  required; the minisign key is a CI secret.

## 4. Goals / Non-goals

**Goals**

- Every signed artifact can carry an ML-DSA signature that new clients check
  and old clients never see.
- Each purpose's owner can require it, after which a missing or invalid one is
  a refusal (0076 rows 1 and 3).
- A post-quantum root for the manager's releases that machines learned before
  anyone could forge the old one.
- No change to what an existing client downloads, parses or verifies.

**Non-goals**

- **Replacing minisign.** Every installed manager, every vendor's CI and
  `install.sh` speak it; removing it is a flag day this RFC does not need.
- **"Either signature is enough."** That is the classical assurance with
  extra bytes (0076 §5.1, 4).
- **A post-quantum `install.sh`.** No ML-DSA verifier is a stock shell tool,
  and fetching one from the same mirror would verify nothing (row 13).
- **A PKI, keyless signing or a transparency log.** A checkpoint log for
  historical attestations is named as the way to date a pre-compromise
  signature (§5.7), not built.

## 5. Design

### 5.1 Typed keys and signature sets

Value types in `domain`, beside the strings that exist; nothing in `domain`
imports a crypto package:

```go
// internal/domain — illustrative
type SignatureSuite string // "minisign-ed25519", "mldsa65", "mldsa87", "slhdsa-sha2-256s"

type PublicKey struct {
	Suite SignatureSuite
	Bytes []byte // canonical public encoding; never a private key
}

// ID is the first 16 hex digits of SHA-256(suite || 0x00 || bytes), for
// display and lookup; minisign's own id stays its display for Ed25519 keys.
func (k PublicKey) ID() string

type SignatureEntry struct {
	Suite SignatureSuite
	KeyID string
	Bytes []byte
}
```

A key's text form is `<suite>:<base64>`; a bare base64 line is minisign, as
today, so every existing setting, roster and flag still parses. Parsing
replaces the three 42-byte checks (§3.7).

Ports: the legacy ones stay as they are. Two are added, both optional
capabilities found by type assertion, as `SigningKeyRotator` is:

```go
type SuiteSigner interface { // beside Signer
	SignSet(ctx context.Context, data []byte, purpose string) ([]domain.SignatureEntry, error)
	PublicKeys(ctx context.Context) ([]domain.PublicKey, error)
}
type SetChecker interface { // beside SignatureChecker
	// CheckSet verifies entries over data for purpose and reports, per
	// trusted key, whether it verified. It never decides policy.
	CheckSet(data []byte, purpose string, entries []domain.SignatureEntry,
		trusted []domain.PublicKey) []domain.KeyResult
}
```

Policy — which suites are required — is a function in `domain` over those
results, applied by the lifecycle; adapters only verify.

### 5.2 Where the signatures travel

Two layouts, because a bundle cannot carry a file its `SHA256SUMS` does not
list: the checksum verifier refuses, fail-closed, any file but `SHA256SUMS`
and `SHA256SUMS.minisig` that the list omits (`checksum.go:158-224`). A
signature over `SHA256SUMS` cannot be listed in it, since it would have to sign
its own digest; unlisted, it makes every installed manager refuse the bundle.

- **Inside a product bundle: a second manifest.** `PQSUMS` (row 8 names it),
  in `SHA256SUMS`'s own format, lists every file except the four manifest and
  signature files; `PQSUMS.sigs` carries the ML-DSA signatures over `PQSUMS`'s
  bytes; and `SHA256SUMS`, written last, lists both. An old manager checksums
  them like any other file and signs nothing new. A new manager verifies each
  manifest against the files on its own, each complete, and requires
  `SHA256SUMS` with its `PQSUMS` and `PQSUMS.sigs` lines set aside to name
  exactly `PQSUMS`'s files with the same digests, so neither can vouch for a
  file the other does not. Those two lines are the only difference allowed.
  `release sign` (P3) writes them in that order.
- **Everywhere else: a sibling `<file>.sigs`** — beside a manager release's
  `SHA256SUMS` (a release asset today's `install.sh` and manager feed never
  fetch, so it costs them nothing; the P1 feed fetches it), the channel index
  (a third OCI layer, which today's reader skips by media type,
  `source/oci/index.go:72-80`), attestations, fleet rows, facts,
  support archives and desired-state documents. Not every pre-P1 reader
  ignores an extra object: `fleet list` fetches every key not ending in
  `.minisig` as a row (`fleet_list.go:505-520`) and would report each `.sigs`
  as a broken one. So machines write them only after their authority runs P1
  (0076 row 2), and P1 measures each surface (§10).

The signature file, in both layouts (row 8):

```json
{
  "format": "morzer.signatures/v1",
  "purpose": "release",
  "signatures": [
    {"suite": "mldsa65", "key_id": "3f9a…", "signature": "base64…"}
  ]
}
```

- **Signed bytes are the artifact's exact bytes** — `PQSUMS`, a manager
  release's `SHA256SUMS`, `index.json`, the attestation statement, the fleet
  row, the support archive, the desired-state ciphertext — never a
  re-serialisation. Outside a bundle the minisign and ML-DSA signatures are
  over the same bytes; inside one, over two manifests required to agree.
- **The purpose is the ML-DSA context string** (`morzer-release`,
  `morzer-manager`, `morzer-channel-index`, `morzer-attestation`,
  `morzer-fleet`, `morzer-facts`, `morzer-support`, `morzer-desired-state`),
  so a signature made for one purpose fails as another, which a measured run
  confirms (§3.8). The `purpose` field is display; the verifier supplies the
  context it expects.
- **Metadata that is signed lives in the signed bytes.** Desired state and
  facts carry their product, installation and serial in the trusted comment
  today (§3.6); under a post-quantum signature they are checked from the
  document body, which the signature covers, and the comment check stays for
  minisign.
- **Bounded:** the file at 64 KiB, at most four entries, each signature at its
  suite's exact length, unknown suites and duplicate key ids refused, and at
  most one verification per trusted key. 64 KiB holds an ML-DSA-87 and an
  SLH-DSA-SHA2-256s signature in base64 together (about 45 KiB). The same
  change bounds the product verifier's and attestation verify's reads of
  `.minisig` and `SHA256SUMS`, which have none (§3.2, §3.6).
- **Old clients** read every file they read today, in its format, and verify
  it as they do now; inside a bundle `SHA256SUMS` gains two lines they
  checksum without understanding.

### 5.3 The provider

ML-DSA through Go's `crypto/mldsa`, which needs the `go` directive at 1.27 (row
5). ML-DSA-65 for vendor, machine and authority keys; ML-DSA-87 for the
manager's root (row 6). Keys stored as the 32-byte seed
(`NewPrivateKey(params, seed)`), in a file of morzer's own format beside the
minisign key, 0400, minted exclusively as the minisign key is. Signing uses
`SignDeterministic` only if a review asks for it; the default is hedged.
SLH-DSA is P5 and has no provider yet (row 7). No ML-DSA or SLH-DSA code of
morzer's own, ever (row 3).

### 5.4 Stages

**P1 — readers.** Typed keys parse wherever a key is accepted
(`release trust add`, `--signing-key`, the roster, `sync.authority`); a
`.sigs` file beside an artifact, or `PQSUMS` in a bundle, is verified when
present. The manager feed, which downloads exactly `SHA256SUMS`, its
`.minisig` and the archive today (`managerfeed/github/github.go:101-119`),
also asks for `SHA256SUMS.sigs` and records a missing one as absent, not as an
error; `self-update --from` reads it from the directory when it is there
(`cli/commands.go:1387`, `:1407`); `managerfeed/signed` bounds it at 64 KiB,
as it bounds the minisign signature (`signed.go:47-51`). Without that fetch
the `manager` row of P4 could never be met.
`doctor`, `release verify`, `attest verify`, `fleet list` and `support inspect`
report per-suite coverage (`minisign ✓, mldsa65 ✓`, or `mldsa65 absent`).
Nothing is required yet; a missing `.sigs` changes no outcome. The read bounds
of §5.2 land here.

**P2 — the manager's post-quantum root.** An ML-DSA-87 key pair generated
offline; its public key compiled into the next manager release beside
`morzer.pub`, still not required; its fingerprint published through channels
that do not share the release mirror (row 12). Machines that `self-update` or
re-run `install.sh` to that release now hold the root, learned while the
minisign root is still unforgeable. That is the whole of the bootstrap for
existing machines, and why it must happen early.

**P3 — dual signatures everywhere.** A manager release's `SHA256SUMS.sigs`
is made offline with the root and attached to the draft release before it is
published, beside the `.minisig` CI makes (row 14). A
new `release sign` command, run on a built bundle, writes `PQSUMS` and
`PQSUMS.sigs` with the vendor's ML-DSA key, re-lists `SHA256SUMS`, and signs
it with the minisign key too if given one, so a vendor no longer needs the
minisign CLI (row 9). Without that key it refuses a bundle that already
carries `SHA256SUMS.minisig`: the rewrite would leave a signature over the old
bytes, and a manager with any trusted key refuses a signature that does not
verify, required or not (`verify/minisign/minisign.go:118-130`). `release index` writes `index.json.sigs`. The machine
gains an ML-DSA key beside its Ed25519 key, minted at `init` and by an `installation
rotate-signing-key` that stages, records and activates both together; every
statement it signs gets both. `state key generate` makes an authority both.
The installation's signing record carries typed keys, and retired ones keep
their suite (an installation schema bump); attestations gain predicate v5
with typed keys; the roster goes to schema 2 with up to one key per suite per
entry; the fleet row bounds `SigningKey` by suite, not at 300 characters.

**P4 — required, per purpose.** Each purpose's owner raises its mode
(0076 §5.2):

| Purpose | How it is raised | What `required` refuses |
| --- | --- | --- |
| `manager` | compiled into a manager release | a manager release without a valid `mldsa87` signature from the embedded root; `self-update` to it |
| `release` | the operator (`release.require_pq`), or the vendor's signed index raising it (row 10) | a bundle or channel index without a valid ML-DSA signature from a trusted ML-DSA key; a rollback to such a release |
| `machine` | the operator, once both keys exist | (nothing on the machine) — readers holding a two-suite roster entry refuse a row, attestation or support archive without both |
| `authority` | the machine's operator, by pinning an ML-DSA authority key | a document without a valid ML-DSA signature from it |

A stripped `.sigs` or `PQSUMS` under `required` is a refusal, never a minisign-only
acceptance (row 2). A minisign signature is still required where it is today;
`required` adds, it does not replace.

**P5 — an independent family, and retirement.** For the manager root, an
SLH-DSA-SHA2-256s key under separate custody, both required; the minisign
release key kept for old clients as an archive-only lane, or retired once
every supported manager is past P4. High-volume machine statements stay
ML-DSA alone.

### 5.5 Floors and rollback

The `release` purpose records the highest vendor policy accepted
(`crypto.release.policy_epoch`, 0076 §5.3) beside the existing sequence and
version floors. `rollback --allow-older` still lowers the installed version,
and is refused if the older release does not meet the current mode.
`installation import` and `restore` carry the record; a lower one follows
0076 row 8. The `manager` floor is compiled into the binary, so no state file
lowers it; the way back to an older manager is `install.sh`, which is
deliberately outside the floor and is what break-glass means for the manager.

### 5.6 Keys changing hands

- **Vendor keys:** `release trust add` then `remove`, as today; `remove`
  refuses to leave a required suite without a key, as it already refuses to
  leave a required signature without one (`trust.go:119-127`). No signed
  keyset statement until a vendor needs one (row 15).
- **Machine keys:** both suites rotate together through the existing
  stage–record–activate steps; an attestation carries both current keys and
  every retired one with its suite, and a statement signed under a retired key
  verifies as signed-by-predecessor, as it does now.
- **A compromised key** is retired and replaced; nothing it signed is
  re-signed by its successor (0076 §5.1, 7).

### 5.7 History

Attestation v1–v4 statements and their `.minisig` stay readable, byte for
byte, with their trusted comments. A historical signature is reported as what
it is — "valid minisign signature, made before this installation required
mldsa65" — and never upgraded. If Ed25519 is broken, a pre-break signature is
indistinguishable from a forgery without an independent dated record; an
attestation checkpoint pushed to a target or a transparency log would be one,
and is named here, not built.

### 5.8 Alternatives considered

- **COSE or JWS with RFC 9964's ML-DSA algorithms.** Standard, and an
  encoding morzer alone would read, through a dependency it does not have,
  for signatures over a file it already signs. The `.sigs` file holds standard
  ML-DSA signatures and nothing of morzer's own but a list (row 8).
- **A v2 manifest with SHA-384 or SHA-512 digests**, as the source proposes.
  A second manifest is needed inside a bundle anyway, for the completeness
  rule (§5.2), but not a new digest: SHA-256's preimage resistance is not the
  weak link against a quantum adversary, and `PQSUMS` in `SHA256SUMS`'s own
  format is read by the parser that exists and compared entry for entry with
  it, `SHA256SUMS`'s lines for the two `PQSUMS` files aside. A different digest would make the two
  manifests impossible to compare that way (row 11).
- **A sibling `SHA256SUMS.sigs` inside the bundle**, as everywhere else.
  Every installed manager would refuse the bundle for carrying an unlisted
  file (§5.2). Rejected.
- **circl's ML-DSA instead of Go's**, keeping the 1.26 floor. circl is already
  in the module graph, so no download; but it would become a direct
  dependency of the trust path while the standard library has the same
  algorithm. Row 5 raises the floor instead; this stays the fallback if that
  is ever reversed.
- **One chain member per signature.** `verify.Chain` stays checksum plus
  signatures; a member per untrusted signature would let the artifact decide
  how many checks run. One set verifier enforces the policy over all of them.

## 6. Tests

- FIPS 204 vectors through `crypto/mldsa`, and a cross-check against circl's
  implementation for the same keys and messages.
- Old manager, new artifacts: the previous release installs and verifies a
  bundle carrying `PQSUMS` and `PQSUMS.sigs` (listed), and `self-update`s from
  a release carrying `SHA256SUMS.sigs`, unchanged.
- Two manifests that disagree — a file in one and not the other, or one
  digest different — are refused by a new manager in every mode once
  `PQSUMS` is present; a bundle `release sign` wrote, whose `SHA256SUMS` has
  exactly the two extra lines for `PQSUMS` and `PQSUMS.sigs`, is accepted.
- New manager, old artifacts: no `.sigs`, every mode below `required`
  behaves as today; under `required`, refused.
- Strict refusals: missing, truncated, oversized, duplicate-key, unknown-suite,
  wrong-context and wrong-key `.sigs`; a `.sigs` over different bytes than the
  `.minisig`; a valid ML-DSA signature with an invalid minisign one.
- `release sign` without the minisign key, on a bundle carrying
  `SHA256SUMS.minisig`, is refused and leaves every file as it was.
- The manager root: a release signed with the wrong root, without `.sigs`, or
  from a mirror serving an older signed release, is refused before anything
  executes.
- `trust remove` leaving a required suite keyless is refused.
- Rotation: a fault at each step of the two-suite rotation leaves both old
  keys or both new keys active; attestations across the rotation verify as
  current and predecessor.
- Roster schema 2: a schema 1 reader refuses it; a two-suite entry refuses a
  row signed by one suite only.
- Bounds: a 10 MiB `.minisig` or `SHA256SUMS` is refused by the product
  verifier and by `attest verify` without being read whole.
- Linux and macOS builds on amd64 and arm64; binary size and verification time
  recorded with the release.

## 7. Docs

The verification explanation gains the two-suite model and what `required`
means; the release how-to gains `release sign`; the self-update and install
pages say which root a release is verified against and how to check the
post-quantum root's fingerprint out of band; the security model lists, per
purpose, whether a post-quantum signature is required yet.

## 8. Out of scope

- **Verifying a product bundle before extracting it.** Its signature lives
  inside the archive (RFC 0004), so verifying first means a detached
  signature outside it; that is a change to every source and to how bundles
  are published, with the same value before and after this RFC.
- **Signing a backup's manifest.** `backup.json` is unauthenticated and its
  checksums prove integrity only against an honest store. That is true with
  Ed25519 today and is its own design (row 16).
- **A post-quantum `install.sh`** (row 13).
- **FIPS-validated signing**, which `crypto/mldsa` does not offer under the Go
  FIPS module v1.0.0 (§3.8).

## 9. Risks

- **The root is bootstrapped late.** If P2 ships after a quantum computer
  exists, the new root was learned through a forgeable channel. That is why
  P2 is early and depends on nothing but P1.
- **Raising the `go` floor** drops anyone building from source on 1.26.
  Accepted by row 5; circl is the fallback.
- **Vendors never adopt `release sign`.** Then `release` stays minisign-only
  for their bundles, honestly reported as such; morzer cannot raise a
  vendor's floor for it.
- **The machine's second key doubles what a host compromise yields.**
  Nothing new is exposed: both keys sit beside each other under the same
  0400 rule, and a host compromise already yields the first.
- **FIPS 204 will be revised** (the planning note, §3.8). The suite names are
  immutable; a revised algorithm that is not wire-compatible is a new suite.

## 10. Unresolved questions

- How each pre-P1 reader treats an extra sibling `.sigs` object (§5.2):
  known for the OCI channel index (skipped) and `fleet list` (reported as a
  broken row); attestations, facts, support archives and desired state are
  measured in P1 against the oldest supported release.
- ~~Which channels publish the manager root's fingerprint (row 12).~~ Ruled
  on 2026-12-05: row 12's three.
- Whether OpenSSL 3.5 (or another tool) can make the offline SLH-DSA
  signatures P5 needs; not checked for this RFC.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Additive until retirement: every file an old client reads keeps its name, format and meaning and verifies as it does today; post-quantum signatures travel in files an old client never fetches, or, inside a bundle, lists and checksums without understanding** (§5.2). Every installed manager, vendor CI and `install.sh` depends on the current files; changing them is a flag day, and P2–P4 all assume old and new clients read the same artifacts. |
| 2 | `LOCKED` | **Under `required`, both suites must verify; a missing or invalid post-quantum signature is a refusal, never a minisign-only acceptance** (§5.4). An either-or rule gives classical assurance; 0076 row 3 forbids the fallback, and every strict test in §6 is written to this. |
| 3 | `LOCKED` | **No ML-DSA or SLH-DSA implementation of morzer's own**: Go's standard library, or a reviewed library named by row 7, only. |
| 4 | `LOCKED` | **The manager's post-quantum root is provisioned in a release, out of band of the mirror, while the minisign root is still trusted, and before any manager release requires it** (P2). Requiring it first would strand every machine; provisioning it later through a forgeable channel would make it worthless. 0076 row 4 for this purpose. |
| 5 | `ASSUMED` | **Raise the `go` directive to 1.27 for `crypto/mldsa`.** **Lean:** yes, in P1's release, moving CI's floor job from 1.26.0 to 1.27.0: the standard library has the algorithm, and the floor exists to be raised deliberately (`ci.yml:207-210`). If refused, circl's `sign/mldsa`, already in the module graph, as a direct dependency. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 34.)* |
| 6 | `ASSUMED` | **Parameter sets.** **Lean:** ML-DSA-65 for vendor, machine and authority keys; ML-DSA-87 for the manager root, where signatures are rare and the key is compiled in. Measured sizes (§3.8) fit every bound in §5.2. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 7 | `ASSUMED` | **The SLH-DSA provider and the second root's custody** (shared model §7, third decision). **Lean:** P5 only; verify with circl's `sign/slhdsa` (FIPS 205, in the module graph) once its review is accepted; sign offline with a tool chosen then; until a provider and a second custodian exist, the diverse profile is reported as unavailable, not approximated. Was `OPEN`; ruled by the author 2026-12-05: as leaned. It rests on two things unconfirmed on 2026-12-05: circl's `sign/slhdsa` passing that review, and an offline tool able to make the signatures (§10). |
| 8 | `ASSUMED` | **The wire format and file names.** **Lean:** a versioned JSON list of standard detached signatures over the signed file's exact bytes, purpose as the ML-DSA context (§5.2), over COSE or JWS (§5.8); named `<file>.sigs` beside an artifact, and `PQSUMS` with `PQSUMS.sigs` inside a bundle. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 29.)* |
| 9 | `ASSUMED` | **A `release sign` command writes `PQSUMS` and `PQSUMS.sigs`, re-lists `SHA256SUMS`, and signs it with minisign too when given that key; without the key it refuses a bundle already carrying `SHA256SUMS.minisig`, which the rewrite would invalidate** (P3). There is no ML-DSA equivalent of the minisign CLI for vendors to run by hand, the order of the three writes is easy to get wrong by hand, and `release index` already signs in process. *(Refined by decisions 46, 51, 54 and 55.)* |
| 10 | `ASSUMED` | **Where the vendor's `release` policy comes from.** **Lean:** an operator setting, `release.require_pq`, plus an optional `policy_epoch` and required suites in the signed channel index that can raise it and never lower it. Optional fields in schema 1, not a schema 2: today's parser ignores unknown fields but refuses any other schema (`domain/channel_index.go:86-94`), and a refused index leaves an older manager on its previous one until it expires and unattended updates are held. A machine installing from a path has only the operator's setting, as it has only the installed floor today (RFC 0037). Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 11 | `ASSUMED` | **Inside a bundle, a second manifest in `SHA256SUMS`'s own format, required to agree with it on every file but the two `PQSUMS` files it adds; no new digest** (§5.2, §5.8). The completeness rule forces a second listed file; SHA-256 is not the weak link, and one format lets the existing parser read both and compare them. |
| 12 | `ASSUMED` | **How the manager root's fingerprint is published out of band.** **Lean:** the release notes of the P2 release, the documentation site, and a signed git tag, each independent of the release mirror; docs show how to compare them, and `morzer version --json` prints the compiled-in fingerprint. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 13 | `ASSUMED` | **Strict bootstrap for a new machine** (`install.sh`). **Lean:** `install.sh` stays minisign and is labelled compatible; a new machine's post-quantum assurance starts with the manager it installs, whose release can be checked by digest against the out-of-band channels of row 12, and every `self-update` after is verified post-quantum. `curl \| sh` is not presented as independent trust. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 14 | `ASSUMED` | **Release signing custody** (shared model §7, third and fifth decisions, in part). **Lean:** the ML-DSA manager root never enters CI. Releases are already drafts published by hand (`.goreleaser.yaml:132`, `:140`), so a maintainer signs `SHA256SUMS` offline and attaches `SHA256SUMS.sigs` before publishing; and the minisign job moves behind a GitHub environment with required reviewers, which it lacks today (§3.4). Repository settings are the maintainers'. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decisions 21, 53 and 56.)* |
| 15 | `ASSUMED` | **Signed keyset or key-transition statements.** **Lean:** not built until a vendor or the manager root needs to rotate without a release in between; rotation stays `trust add`/`remove` for vendors and a manager release for the root. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 16 | `ASSUMED` | **Backup manifest authenticity** (the source's M-S6). **Lean:** a separate RFC: `backup.json` is unauthenticated with Ed25519 too, and signing it means deciding which key a rebuilt machine checks it against before restoring, which is a recovery question, not a post-quantum one. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 17 | `ASSUMED` | **Typed keys parse as `<suite>:<base64>`, with a bare line meaning minisign**, and replace every 42-byte check (§3.7, §5.1). Every existing setting, roster and flag keeps parsing. *(Refined by decisions 25 and 26.)* |
| 18 | `ASSUMED` | **The machine's two keys rotate together, through the existing stage–record–activate steps**, and the installation's signing record, attestation v5 and roster schema 2 carry them (§5.6). One rotation operation with one undo is what `rotate.go` already is; two would double the states a crash can leave. *(Refined by decisions 45, 49 and 75. Superseded in part by decision 85: a plan that moves no ML-DSA key rotates the minisign key alone.)* |
| 19 | `ASSUMED` | **Signed metadata moves into the signed bytes**: desired state and facts are checked from the body under ML-DSA, and the trusted-comment check stays for minisign (§5.2). A free-form comment is not a structured, typed field. *(Refined by decisions 44 and 66.)* |
| 20 | `ASSUMED` | **Read bounds land in P1** for the product verifier and `attest verify` (§5.2). Unbounded reads of attacker-supplied files are a gap whatever the algorithm, and larger signatures make the bound worth stating. *(Refined by decisions 22 and 23.)* |
| 21 | `ASSUMED` | *(2026-12-07, from #555; see `logs/rfc-0078.md`, the unlisted entry at 2026-12-05T13:40:00Z)* **Decision 14's environment is named `release`.** Decision 14 moves the minisign job behind a GitHub environment without naming one, and the repository had none whose name to follow. The `release` job, the only one that reads `MINISIGN_SECRET_KEY`, runs in it whole: goreleaser signs `SHA256SUMS` inside the run that creates the draft, so a signing job split from it would be a second signing path (`release.yaml:29-38`). The required reviewers, a deployment rule for `v*` tags and the secret are set on that environment, and the repository-level secret is removed. Those are repository settings, the maintainers'. |
| 22 | `ASSUMED` | *(2026-12-07, from #558 and P1's build; see `logs/rfc-0078.md`, the unlisted entries at 2026-12-05T02:50:00Z, 02:51:00Z and 02:53:00Z, and D1, decision 20's entry at 2026-12-07T01:43:28Z)* **Refines decision 20: the bounds.** A detached signature read from a file that comes from outside this machine's own state is read to 64 KiB, the bound the manager feed, `support inspect` and the OCI index already held one to, and the size §5.2 gives a `.sigs` file: a `.minisig` in the product verifier and in `attest verify`, and every `.sigs` (`verify/minisign/minisign.go:199`, `domain/signature.go:216-221`). `SHA256SUMS` and `PQSUMS` are read to 4 MiB, `ports.MaxSumsSize`, which fits the extraction cap's 20,000 entries at about 200 bytes a line, and `release build` refuses to write a longer list, so every manager reads what it builds (`ports/source.go:363-368`, `release/sums.go:60-66`). `attest verify` reads a statement to 1 MiB, `ports.MaxObjectBytes`, the bound a statement already crosses a target with. A signature read off a target is held to the same 1 MiB by `GetObject` (`ports/target.go:177-183`), which §3.10 leaves out, and stays there. `attest push` and the facts reads take only this machine's own state and stay unbounded, and `install.sh` stays as decision 13 leaves it. |
| 23 | `ASSUMED` | *(2026-12-07, from #558, its review and P1's build; see `logs/rfc-0078.md`, the unlisted entries at 2026-12-05T02:52:00Z and 03:59:15Z, and D1, decision 20's entry at 2026-12-07T01:43:28Z)* **Refines decision 20: a file past its bound is refused, and only one that does not exist is absent.** Each bounded read stops one byte past its bound, through a limited reader, so a file larger than its size says, a procfs file or one replaced after a stat, is never read whole; a stat, where one is taken, only refuses early and names the size (`verify/read.go:19-38`, `support_inspect.go:380-425`). Past its bound a file is refused by name and bound, never truncated and checked. Only a file that does not exist is absent. One that exists and cannot be read, its bound included, is refused, so an oversized `SHA256SUMS` cannot switch the checksum check off, as it could when the checksum verifier took any read error for an absent file (`checksum.go:105-127`). `release verify` and its kin fail with the error. `attest verify` reports a statement whose signature cannot be read as unreadable, a problem, and the statement still joins the chain; a signature that is a link to nothing is unreadable, never unsigned (`attest_verify.go:155-160`, `:230-245`). |
| 24 | `ASSUMED` | *(2026-12-07, from P1's build and #626's review; see `logs/rfc-0078.md`, D2, the unlisted entry at 2026-12-07T01:43:38Z, and the first review entry at 05:35:35Z)* **A signature set that is present is judged from P1.** A `.sigs` or `PQSUMS.sigs` that is malformed is refused. Then, suite by suite: a signature that verifies against a trusted key of its suite is verified; signatures of a suite the installation trusts no key of are reported unverified and change nothing; and signatures of a suite it trusts a key of, none of which verifies against one, refuse the artifact, required or not, as a minisign signature that verifies against no trusted key does (`verify/minisign/minisign.go:155-162`). Accepting such a set on minisign alone would be the weaker retry 0076 decision 3 forbids. A suite the set carries no signature of is absent, and an absent set changes nothing, until that purpose's mode is required or a vendor's `--signing-key` names a key of the suite (decision 33) (`domain/signature.go:336-411`). *(Refined by decisions 58, 62 and 66.)* |
| 25 | `ASSUMED` | *(2026-12-07, from P1's build and #626's review; see `logs/rfc-0078.md`, D3 and D14, decision 17's entries at 2026-12-07T01:43:48Z and 01:45:38Z, and its entry at 02:26:38Z)* **Refines decision 17: each suite is judged over its own keys.** A verifier or checker judges the trusted keys of its own suites, and a suite with no trusted key has no opinion. The minisign verifier skips a key of another suite rather than refusing it as a malformed minisign one; the chain asks only the members that judge a key's suite about it, and refuses a key none judges (`verify/minisign/minisign.go:375-399`, `verify/chain.go:101-133`); and the minisign checker that the channel index, `attest verify`, `support inspect`, fleet rows and desired state share reads a minisign key bare or named with its suite (`sign/minisign/minisign.go:321-332`). Until P4 a required signature is a minisign one. `require_signature`, `update.auto_apply` and `sync.allow_release` need a trusted minisign key, and the last one cannot be removed while a signature is required (`domain/installation.go:1465`, `:1480`, `:1533`, `trust.go:119`). `init` refuses a `--signing-key` list with no minisign key unless given `--require-signature=false`, except in a repair over an installation that exists, and it asks again under the lock whether one does (`init.go:197`, `:416-420`, `:1763-1777`). The channel index is consulted only when a minisign key is trusted (`channel_index.go:188-191`). Keys are stored canonically, a minisign key bare, so a 0.23 manager reads every line it could before (`trust.go:153-161`, `init.go:164-176`). Decision 17's "every 42-byte check" is every check on a key morzer accepts: the roster's and `MinisignKeyID`'s are the parser now, and `keyfile.go`'s, which encodes this machine's own minisign key, stays (`keyfile.go:61`). |
| 26 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D4, decision 17's entry at 2026-12-07T01:43:58Z)* **Refines decision 17: a slot that holds one key takes a minisign key until it holds one per suite.** Typed keys parse wherever a key is accepted. A schema 1 roster entry, `sync.authority` and `support inspect --key` each hold one key, and fleet rows, desired state and support archives are verified with it as minisign's, so an ML-DSA key there could only replace the key they are checked with. The roster and `sync.authority` refuse one, and `support inspect --key` reports the archive unchecked, each saying why (`domain/fleet_roster.go:211-217`, `settings.go:590-598`, `support_inspect.go:572-584`). The roster gains a key per suite with schema 2, in P3; where the authority's second key goes is decision 27. *(Refined by decisions 43, 60 and 61.)* |
| 27 | `OPEN` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D4, decision 17's entry at 2026-12-07T01:43:58Z)* **Where a machine pins its authority's ML-DSA key.** P3 has `state key generate` make an authority both keys, and P4 raises the `authority` purpose by the operator pinning an ML-DSA authority key (§5.4). But `sync.authority` holds one key (`domain/sync.go:35`), and no phase says where a second is pinned beside it. Delegated to P3's build, which first gives an authority an ML-DSA key. *(Settled by decision 43.)* |
| 28 | `ASSUMED` | *(2026-12-07, from P1's build and #626's review; see `logs/rfc-0078.md`, D5, the unlisted entry at 2026-12-07T01:44:08Z, and the second review entry at 05:35:35Z)* **Where P1 verifies a set, and where it only reports one.** In P1 a trusted ML-DSA key can exist only in `policy.signing_keys`: the manager's root is P2's, and the machine's key, attestation v5, roster schema 2 and the authority's second key are P3's. So a set is verified for a product bundle and the channel index; beside a manager release it is fetched, bounded, parsed and judged against no key until P2 (decision 35); and `attest verify`, `fleet list` and `support inspect` report one present or absent and never read it (`attest_verify.go:247-252`, `fleet_list.go:668-671`, `support_inspect.go:262-263`). A set is present when the listing names it or its lstat succeeds, and absent otherwise: the artifact beside it was just read from the same directory, and the failure left, a name past `NAME_MAX` once `.sigs` is added, means no set can be there. A present set reads as unverified (`domain/signature.go:421-431`), and is reported beside a signature that cannot be read and for a row whose fetch failed. Desired state and facts are not touched in P1. *(Refined by decisions 59 and 63.)* |
| 29 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D6 and D7, decision 8's entries at 2026-12-07T01:44:18Z and 01:44:28Z)* **Refines decision 8: the signature file's grammar, and the channel index's layer.** The file is decoded strictly. `format` is exactly `morzer.signatures/v1`; `purpose` must equal the verifier's, though it selects nothing, so a mismatch is malformed; signatures are standard base64, as minisign's files are; and `key_id` is a key's id, the first 16 lowercase hex digits of SHA-256 over the suite, a zero byte and the key. There are one to four entries, each its suite's exact length, and an unknown field, a repeated key id, a minisign entry and a suite §5.1 does not name are refused (`domain/signature.go:103-119`, `:243-299`). `slhdsa-sha2-256s`, which §5.1 names, is known at 29,792 bytes and reported unavailable, so the P5 release that adds it does not make every P1 to P4 manager refuse the file. The channel index's set is the OCI layer `application/vnd.morzer.channel.index.v1.sigs`, held to `MaxIndexLayerSize`, §5.2's 64 KiB; an artifact without it reads as before and is no problem (`source/oci/index.go:26-33`, `:74-88`). |
| 30 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D8, the unlisted entry at 2026-12-07T01:44:38Z)* **Coverage leaves a verifier through a port of its own.** A verifier that can say what it found per suite is a `CoverageReporter`, optional, beside `SignatureReporter` and apart from it (`ports/source.go:302-313`). The chain passes on whichever member last reported a key, so an ML-DSA member reporting through `SignatureReporter` would replace the minisign key id an update records as `signature_verified`. The ML-DSA verifier is no `SignatureReporter`, and the release record names the minisign key until P4 decides what a release records (`verify/chain.go:62-90`, `update.go:1060-1061`, `verify/mldsa/mldsa.go:34-38`). P1 stores no per-suite result: no release-record field, and no schema bump for one. |
| 31 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D9, the unlisted entry at 2026-12-07T01:44:48Z)* **`doctor`'s per-suite coverage is RFC 0076's report.** §5.4 lists `doctor` among the commands that report coverage, and 0076's P1 builds `doctor`'s per-purpose report from the signature algorithms of the trusted keys. This RFC adds no `doctor` check of its own; that report reads keys through `domain.ParsePublicKey` (`domain/signature.go:58-95`), so one vocabulary reaches `doctor`. Until 0076's P1 ships, `doctor` reports no signature coverage. |
| 32 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D10, the unlisted entry at 2026-12-07T01:44:58Z)* **Typed keys in installation state share the schema bump of the release P1 ships in.** A typed key in `policy.signing_keys`, read by a 0.23 manager after a downgrade, would fail every verification as a malformed minisign key, where `SECURITY.md` promises a refusal, not a misreading. Installation schema 29 is unreleased, and 0.23, at 28, already refuses it (`domain/installation.go:155`, `CHANGELOG.md:10-11`). P1 merged before any release after 0.23.0, so it shares 29 and adds no bump of its own. *(Refined by decisions 77 and 98.)* |
| 33 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D11, the unlisted entry at 2026-12-07T01:45:08Z)* **A vendor's `--signing-key` requires a signature of each suite it names a key of.** `release verify` and `release push` set `Required` and `Authoring` from `--signing-key`, and `Required` is one bool (`cli/release.go:381`, `cli/release_push.go:94-99`). With typed keys, an ML-DSA key there needs a `PQSUMS.sigs` entry of its suite that verifies against a given key; a suite no given key names has no opinion; and from an installation, `Required` keeps `require_signature`'s minisign meaning (`verify/mldsa/mldsa.go:90-91`, `domain/signature.go:398-405`). |
| 34 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D12, decision 5's entry at 2026-12-07T01:45:18Z, and its entry at 01:48:16Z)* **Refines decision 5: what moves with the directive.** The golangci-lint pin moves when the pinned release cannot lint the module on the new floor and on the current patch release. 2.12.2 refuses a go 1.27.0 module, and 2.13.0 to 2.13.2, though 2.13.0 is the first built with go1.27.0, cannot read go1.27.4's export data, so the pin is 2.14.0, the lowest that lints the module clean on both (`ci.yml:45`). The `golang` image `spikes/macos-host/run.sh` pins at go.mod's version moves too, by its index digest (`run.sh:24`). `CONTRIBUTING.md`'s list of where the number is published names both, with `install.sh`'s kernel comment, and no longer the macOS refusal c8af9465 removed (`CONTRIBUTING.md:206-216`). |
| 35 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D13, the unlisted entry at 2026-12-07T01:45:28Z)* **Only a 404 is an absent `SHA256SUMS.sigs`.** The manager feed asks for a release's `SHA256SUMS.sigs` beside its other three files. A 404 alone is a release that publishes none; any other answer is an error, as for the other three, so a rate limit never reads as no signature (`managerfeed/github/github.go:105-128`, `:193-200`). `managerfeed/signed` reads it to 64 KiB, parses it, and judges it against the compiled-in roots, of which P1 has none: a set is unverified there, and a malformed one refuses the release. P2 adds only the key (`managerfeed/signed/signed.go:56-63`, `:208-231`). |
| 36 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D15, the unlisted entry at 2026-12-07T01:45:48Z)* **§6's FIPS 204 vectors are the standard library's to run; P1's tests pin what morzer depends on.** `crypto/mldsa` already runs published vectors in its own tests (`mldsa_wycheproof_test.go`). P1 tests a known-answer key from a fixed seed, and a cross-check against circl's ML-DSA-65 in both directions for the same seed, message and contexts, circl imported by that one test alone (`verify/mldsa/mldsa_test.go:10`, `:51`, `:117-141`). |
| 37 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, D17, the unlisted entry at 2026-12-07T01:45:58Z, and the unlisted entry at 01:51:56Z)* **§10's measurement, made in P1 against 0.23.0, the oldest supported release.** With a `.sigs` beside each artifact in P3's layout, 0.23.0 reads attestations, facts, support archives and desired state as it does without one. Its `release verify` accepts a bundle whose `SHA256SUMS` lists `PQSUMS` and `PQSUMS.sigs`, and its `self-update --from` a directory holding `SHA256SUMS.sigs`. Its `fleet list` reports a row's `.sigs` as a broken row, as §5.2 says, and as it reports a `facts.age`, which #622 stopped on `main`. So P3 writes a row's `.sigs` only once the authority runs P1 (0076 decision 2). From P1, `fleet list` reads a set beside a row as that row's (`fleet_list.go:531-543`), and remote attestation retention counts `op_X.json.sigs` as `op_X.json`'s companion (`attest_push.go:554-557`). *(Refined by decision 47.)* |
| 38 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0078.md`, the unlisted entry at 2026-12-07T02:29:41Z)* **A reader that prints a line per artifact notes coverage only beside one with a set.** In P1 every artifact's set is absent, so a note on each line of `attest verify` and `fleet list` would read "mldsa65 absent" on all of them. Each line names the post-quantum half of its coverage only when a set sits beside its artifact (`views/attest.go:140-143`, `views/fleet.go:351-353`, `views/release.go:230-241`), and `--json` carries a `signatures` list for every statement, row and archive. `support inspect` and `release verify`, one artifact each, print theirs always (`views/support_inspect.go:62-64`, `views/release.go:223-225`). |
| 39 | `ASSUMED` | *(2026-12-10, from P2's build; see `logs/rfc-0078.md`, decision 12, entry at 2026-12-09T01:13:02Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 12: the fingerprint is the full SHA-256 of `suite \|\| 0x00 \|\| bytes`, in 64 lowercase hex digits; an ML-DSA key's ID is its first 16.** Decision 12 has the fingerprint published and names no value. The ID is 64 bits: enough to name a key on a line, too short to stand against a key made to match it. A minisign key keeps the ID minisign prints, which the entry left out (`internal/domain/signature.go:103-127`). |
| 40 | `ASSUMED` | *(2026-12-10, from P2's build; see `logs/rfc-0078.md`, unlisted, entry at 2026-12-09T01:13:03Z; recorded as proposed on the author's ruling, 2026-12-10)* **The manager root is minted offline by `tools/rootkey`, into a one-line seed file, `mldsa87-seed:<base64>`, created exclusively at 0400.** §5.3 keeps an ML-DSA key as its 32-byte seed, and nothing said what mints the root. The tool runs on Go's `crypto/mldsa`, is never built into the manager, and refuses a path that exists (`tools/rootkey/main.go:29`, `:67-70`). No public key carries the prefix, so a seed pasted where a public key goes is refused rather than read as one. P3's offline signer reads the same file. *(Refined by decision 50.)* |
| 41 | `ASSUMED` | *(2026-12-10, from P2's build; see `logs/rfc-0078.md`, unlisted, entry at 2026-12-09T01:13:04Z; recorded as proposed on the author's ruling, 2026-12-10)* **The root is `morzer.mldsa87.pub`, beside `morzer.pub`, embedded in the manager as `morzer.pub` is.** Decision 4 names no file. It is one line in decision 17's typed-key text, and `signed` embeds a copy a test holds equal to it (`internal/adapters/managerfeed/signed/signed.go:44-53`, `test/suite/self_update_test.go:468`). `signed.New` passes it as the one root. A set with an `mldsa87` signature is verified when one verifies against the root, and refused when none does; a set with no `mldsa87` signature is reported unverified; a release with no set installs as before, since nothing requires one until P4 (`internal/domain/signature.go:387-415`, `signed.go:252-255`). The entry said only verified or refused. |
| 42 | `ASSUMED` | *(2026-12-10, from P2's build; see `logs/rfc-0078.md`, decision 12, entry at 2026-12-09T01:13:05Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 12: `version` prints the fingerprint too, and `--json` lists each compiled-in root; every published copy is held to the compiled-in key by a test.** `version` prints the fingerprint alone on a `pq root` line, whole and unwrapped, and `--json` a `manager_roots` list of suite, ID and fingerprint (`internal/ui/views/reports.go:132-143`), where the entry had the plain line name the suite too. It is a list since P5 may compile in a second family's root (`internal/ui/views/reports.go:25-29`). The release notes compute the 64 digits from `morzer.mldsa87.pub`; `SECURITY.md`, the installation page and the commands reference carry them, held to the key by `test/suite/self_update_test.go:483`. The signed git tag is the maintainer's, at release. |
| 43 | `ASSUMED` | *(2026-12-10, from P3's plan; see `logs/rfc-0078.md`, P3's plan, D1; ruled by the author 2026-12-10: as leaned)* **Settles decision 27: `sync.authority` holds the authority's key of each suite, one per suite, and a bare line still parses as the minisign key.** A second setting beside it would be one more for P4's `authority` purpose to raise; one setting holding a key per suite is what roster schema 2 gives an entry (decision 26). Today the setting holds one key and refuses another suite's, saying there is no place to pin it yet (`internal/lifecycle/ops/settings.go:590-598`, `internal/domain/sync.go:35`). `AuthorityFleetSchema` goes on matching the applied document's signer by the minisign key's ID (`internal/domain/sync.go:176-180`). *(Refined by decision 65.)* |
| 44 | `ASSUMED` | *(2026-12-10, from P3's plan; see `logs/rfc-0078.md`, P3's plan, D2; ruled by the author 2026-12-10: as leaned)* **Refines decision 19 for facts: a facts set is bound to its installation through the signed fleet row, not through the facts' body.** A facts body is the vendor task's output, sealed, and names neither product nor installation (`internal/lifecycle/ops/facts.go:360-370`); under minisign the trusted comment names them (`internal/domain/sync.go:774`). The row names both and carries `FactsDigest`, the sealed facts' SHA-256, which a reader already holds them to (`internal/domain/fleet.go:135-139`, `internal/lifecycle/ops/state.go:732`). So `facts.age.sigs` is judged for purpose `facts` with the roster entry's keys, and the facts format does not change. Binding through the body would change a format other managers read, and take two releases of its own. |
| 45 | `ASSUMED` | *(2026-12-10, from P3's plan; see `logs/rfc-0078.md`, P3's plan, D3; ruled by the author 2026-12-10: as leaned)* **An existing installation gets its ML-DSA key only through `init` or `installation rotate-signing-key`; nothing mints one on first use.** The signing record changes only through the journaled, attested rotation, whose steps stage, record and activate (decision 18, `internal/lifecycle/ops/rotate.go:187-277`), so an installation gets its second key by rotating both, retiring its minisign key as any rotation does. Minting on first use, as the minisign signer's `EnsureKey` mints a missing key (`internal/adapters/sign/minisign/minisign.go:53`), would change the record outside any operation. `doctor` names the rotation to an installation with no ML-DSA key. *(Refined by decisions 71 and 74.)* |
| 46 | `ASSUMED` | *(2026-12-10, from P3's plan and build; see `logs/rfc-0078.md`, P3's plan, D4, and the unlisted entry at 2026-12-10T18:05:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 9: a vendor mints its ML-DSA key with `release key generate PATH`: ML-DSA-65 (decision 6), one line, created exclusively at 0400, its public line printed for `release trust add`. Minisign keys stay the minisign CLI's.** Nothing like `minisign -G` exists for ML-DSA for a vendor to run. The command mints through the signer P3's first PR shipped, refuses a path that exists, and prints the typed line `release trust add` and `--signing-key` take, with its ID (`internal/cli/release_key.go:48`, `internal/adapters/sign/mldsa/mldsa.go:54`). |
| 47 | `ASSUMED` | *(2026-12-10, from P3's plan; see `logs/rfc-0078.md`, P3's plan, D5; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 37: a machine knows its authority runs P1 when `AuthorityFleetSchema()` is 9 or more, and that alone gates both the schema 9 row and the row's `.sigs`.** The schema the authority reads is what the document it last applied states, signed by the pinned key, and it does not lapse with the document (#551, `internal/domain/sync.go:171-180`). With no document applied it is zero, and nothing new is written. The machine's writers build it, in P3's seventh PR. *(Refined by decision 89.)* |
| 48 | `ASSUMED` | *(2026-12-10, from P3's plan; see `logs/rfc-0078.md`, P3's plan, D6; recorded as proposed on the author's ruling, 2026-12-10)* **A fleet row of schema 9 keeps `signing_key` as the minisign line, for readers of schema 8 and earlier, and adds `signing_keys`, one typed key per suite, each bounded at its suite's exact encoded length.** Both are shown, never trusted: a row is checked with the roster entry's keys, never its own (`internal/domain/fleet.go:117-127`). Keeping the field leaves what a reader of schema 8 reads unchanged. *(Refined by decision 64.)* |
| 49 | `ASSUMED` | *(2026-12-10, from P3's plan; see `logs/rfc-0078.md`, P3's plan, D7; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 18: attestation predicate v5 is v4 plus `signing_keys`, the machine's key of each suite, and a `previous_keys[].key` is typed, a bare line meaning minisign.** v5 is read a release before it is written (0076 decision 2), since 0.24 refuses a predicate it does not know by name (`internal/lifecycle/ops/attest_verify.go:138`). *(Refined by decisions 57 and 88.)* |
| 50 | `ASSUMED` | *(2026-12-10, from P3's plan and build; see `logs/rfc-0078.md`, P3's plan, D8, and the unlisted entry at 2026-12-10T15:26:44Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 40: every ML-DSA key file is decision 40's line for its suite, `mldsa65-seed:` or `mldsa87-seed:` and the seed in base64, created exclusively at 0400 and read at any mode; a signer refuses a file of another suite.** The machine's key is `identity.mldsa65.key` beside its minisign `identity.key`, with `.next` while a rotation stages it, and an authority's is its minisign key's path plus `.mldsa65` (`internal/domain/paths.go:149`, `internal/adapters/sign/mldsa/mldsa.go:93`). Reading checks no mode, as the minisign key's read does not: a seed carried to an offline machine on removable media may have no 0400 to keep (`internal/adapters/sign/mldsa/mldsa.go:178-194`, `internal/adapters/sign/minisign/minisign.go:203`). The paths land with their writers. *(Refined by decision 68.)* |
| 51 | `ASSUMED` | *(2026-12-10, from P3's plan and build; see `logs/rfc-0078.md`, P3's plan, D9, and the unlisted entry at 2026-12-10T18:05:01Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 9: `release sign` and `release index` take `--key` once per key, and each file's first line names its kind.** `untrusted comment:` begins a minisign secret key and `mldsa65-seed:` or `mldsa87-seed:` an ML-DSA one; anything else is refused by name. `release sign` needs one ML-DSA key or more, since `PQSUMS.sigs` is what it is for, and at most one minisign key, since `SHA256SUMS.minisig` holds one signature. `release index` needs exactly one minisign key, since every follower requires the index's minisign layer, and signs `index.json.sigs` with any ML-DSA keys given (`internal/adapters/source/oci/index.go:85`). Four ML-DSA keys at most, the signature file's bound (`internal/domain/signature.go:228`). |
| 52 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0078.md`, unlisted, entry at 2026-12-10T15:26:43Z; recorded as proposed on the author's ruling, 2026-12-10)* **`SuiteSigner.SignSet` takes a `domain.SignaturePurpose`, as `SetChecker.CheckSet` does, and the port never mints a key.** §5.1 sketches a `purpose string`. A purpose is one of the eight named, and its context is the one the checker uses (`internal/ports/signer.go:95`, `:151`, `internal/domain/signature.go:199-210`). Minting is the adapter's `Mint` and its rotation's `StageKey`, so when an installation gets its key stays the caller's (decision 45). *(Refined by decision 73.)* |
| 53 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0078.md`, unlisted, entry at 2026-12-10T17:36:40Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 14: `tools/rootkey sign` writes `SHA256SUMS.sigs` only once the set verifies against the compiled-in root through the check `self-update` runs, and never over a file that exists.** Every manager from 0.24.0 refuses a release whose set carries `mldsa87` signatures none of which verify (decision 41), so a set made with the wrong seed, or over another `SHA256SUMS`, would turn a good release into one every 0.24 manager refuses. The tool judges what it made with the exported check before writing (`internal/adapters/managerfeed/signed/signed.go:259-269`, `tools/rootkey/main.go:102`), and creates `-out` exclusively (`tools/rootkey/main.go:117`). |
| 54 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0078.md`, unlisted, entry at 2026-12-10T18:05:02Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 9: `release sign` signs only a bundle whose `SHA256SUMS` verifies against its files, verifies what it wrote with the given keys, and puts every file back on a refusal.** With a `PQSUMS` already there the two lists must agree too, so a bundle changed since `release build`, or with lists that disagree, is refused rather than signed (decision 11, `internal/adapters/verify/checksum/checksum.go:109`). After writing, the bundle is verified as `release verify --signing-key` verifies it, and, given a minisign key, against the key it ships. A refusal after the first write restores every file and removes one that was not there, as a refused `release build` does (`internal/cli/release_build.go:277`). |
| 55 | `ASSUMED` | *(2026-12-10, from P3's build; see `logs/rfc-0078.md`, unlisted, entry at 2026-12-10T18:05:03Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 9: `release build` and `release pack` refuse a bundle carrying `PQSUMS.sigs` as they refuse one carrying `SHA256SUMS.minisig`; `--force` removes `PQSUMS`, `PQSUMS.sigs` and the `.minisig`.** They re-list `SHA256SUMS` and do not rewrite `PQSUMS`, so a rebuild after `release sign` would leave a `PQSUMS` disagreeing with the new list and a set over it, while only the `.minisig` was refused as stale (`internal/cli/release_build.go:223`, `internal/release/sums.go:43`). |
| 56 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 2's guard, the unlisted entry at 2026-12-10T18:43:19Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 14: a manager release is published by the `publish` workflow, which refuses a draft whose `SHA256SUMS.sigs` does not carry the compiled-in root's signature over its `SHA256SUMS`, and then starts the version's docs deploy; the root stays offline.** Decision 14 had a maintainer attach the set and publish by hand, and nothing checked that the set was there before the release went out: a release without one installs on minisign alone. The workflow, started by hand with the tag, downloads the draft's `SHA256SUMS` and `SHA256SUMS.sigs`, runs `tools/rootkey verify`, and publishes only when it passes (`.github/workflows/publish.yaml:84-98`). `verify` is stricter than a self-update: it also requires a signature by the root, where a self-update lets a set with none through as unverified (decision 41) (`tools/rootkey/main.go:165-176`). It holds no key and reads no secret. A release published with the job's token starts no `release: published` workflow, so the job starts the docs deploy itself, by dispatch on the tag. |
| 57 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 4, readers for what an operator checks, the unlisted entry at 2026-12-10T18:49:30Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 49: 0.25 reads predicate v5 and ignores the keys it names; the `signing_keys` field and `schemas/morzer-attestation-v5.json` ship with the writer, in 0.26.** `attest verify` checks a statement against the installation's own record, never the keys the statement names, so no reader needs the field, and a statement is decoded without refusing fields it does not know (`internal/domain/attestation.go:79`, `internal/lifecycle/ops/attest_verify.go:144`). The schema is generated from the types the writer fills, so a field added before the writer would change the v4 schema the writer still validates against (`internal/schema/schema.go:74`). |
| 58 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 4, readers for what an operator checks, the unlisted entry at 2026-12-10T18:49:31Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 24 for statements and archives: a set is judged against the keys their minisign signature is checked against, the installation's signing record, current and retired, or `support inspect --key`; never a key the artifact names.** A key the artifact names is one whoever wrote it chose. The record's keys are taken of every suite but minisign's, which `VerifySignature` judges, so a retired key that keeps its suite (decision 18) is trusted with no further change. Until the machine has an ML-DSA key, a well-formed set beside a statement reads as unverified (`internal/domain/attest_verify.go:82`, `internal/lifecycle/ops/support_inspect.go:562`). |
| 59 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 4, readers for what an operator checks, the entry on decision 28 at 2026-12-10T18:49:32Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 28: from P3, `attest verify` and `support inspect` read the set to 64 KiB and judge it (decision 24).** Malformed, unreadable, a link to nothing, or with a trusted key of its suite and no signature verifying against one, the set refuses the statement or archive. A refused statement is a problem in `attest verify` and still joins the chain, as one whose signature cannot be read does; `support inspect`, which reports rather than fails on a minisign signature it cannot verify, reports the refusal as its verdict and lists the contents (`internal/lifecycle/ops/attest_verify.go:266-293`). |
| 60 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 4, readers for what an operator checks, the entry on decision 26 at 2026-12-10T18:49:33Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 26: from P3, `support inspect --key` is given once per suite, a minisign key among them; the minisign signature is checked against that one and the set against the others.** A second key of one suite, or no minisign key at all, leaves the archive unchecked with the reason said, since an archive carries the machine's minisign signature beside any set (`internal/lifecycle/ops/support_inspect.go:575-582`, `:627-656`). |
| 61 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 5, fleet readers, the entry on decision 26 at 2026-12-10T19:21:01Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 26: a roster of schema 2 gives each entry `key`, one line, or `keys`, a list, and not both; at most one key per suite, each typed or a bare minisign line; and an entry that names keys names its minisign key.** Every row and every facts pair carries a minisign signature, checked against that key, beside any set: the rule decision 60 gives `support inspect --key`. A schema 1 entry still takes only a minisign `key`, and a schema 1 reader refuses a schema 2 roster by its version or by the unknown field, since its decoder is strict (`internal/domain/fleet_roster.go:41`, `:78-98`, `internal/lifecycle/ops/fleet_roster.go:20`). |
| 62 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 5, fleet readers, the unlisted entry at 2026-12-10T19:21:02Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 24 for fleet rows and facts: their sets are judged against the roster entry's keys, never the row's; an entry naming a key of a suite refuses a row, or its facts, without a signature of that suite that verifies against it; with no keyed entry, a set is only noted present.** A row's own `signing_keys` are whatever its writer put there (decision 48). The entry is the operator's statement of what the machine signs with, as a vendor's `--signing-key` is (decision 33), so naming a key of a suite raises that suite for the installation, as decision 2 and §5.4's P4 table have a reader holding a two-suite entry do. The set is read only where the roster's minisign key checked the row (`internal/lifecycle/ops/fleet_list.go:788`, `internal/domain/signature.go:379`). |
| 63 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 5, fleet readers, the entry on decision 28 at 2026-12-10T19:21:03Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 28: from P3, `fleet list` reads the set beside a row the roster's minisign key verified and judges it against the entry's keys; a refused set makes the row `unverifiable`, and a set the entry requires and the row lacks makes it `missing-signature`.** The set is held to 64 KiB and parsed first, and an `unverifiable` row's payload is not shown. The set beside a row nothing authenticated is still only noted present (`internal/lifecycle/ops/fleet_list.go:103-107`, `:868`). |
| 64 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 5, fleet readers, the unlisted entry at 2026-12-10T19:21:04Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 48: a reader keeps each of a row's `signing_keys` that parses, the first of its suite, and drops the rest; 0.25 reads schema 9 and states it in the documents it publishes, and writes 8; 0.26 writes 9.** The field is shown and never trusted, so keeping the first that parses is what bounds each key at its suite's exact length. Schema 9's writer ships a release after its reader (0076 decision 2), so a machine on 0.25 writes 8 to an authority stating 9 (`internal/domain/fleet.go:52-60`, `:1000`, `internal/lifecycle/ops/ops.go:700-705`). |
| 65 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 6, the authority, the entry on decision 27 at 2026-12-10T19:23:00Z and the unlisted entry at 19:38:41Z, and PR 6, review round 1, the entry at 2026-12-11T09:21:01Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 43: `sync.authority` holds a minisign key and at most one `mldsa65` key, none of them blank: a YAML list in the installation's state, where a bare line is still read as one minisign key; `config set sync.authority` and `init --sync-authority` take the keys comma-separated.** A minisign key must be among them: until P4 a required signature is minisign's (decision 25), and the trusted comment and the watermark are checked with it. A key of another suite is refused where it is set, since authorities get ML-DSA-65 (decision 6) and a pinned ML-DSA-87 key would refuse every document; so is a blank entry, which would read as minisign's and refuse every document against an empty key. The watermark and `AuthorityFleetSchema` stay keyed on the minisign key's ID (`internal/domain/sync.go:752`, `:800`, `:178`). The row follows the latest of the three entries. |
| 66 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 6, the authority, the unlisted entries at 2026-12-10T19:23:01Z and 19:38:40Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decisions 19 and 24 for desired state: a document's `.sigs` is judged as every set is, over the ciphertext and before anything is decrypted; pinning an ML-DSA key in `sync.authority` requires a signature by it that verifies.** Malformed or too large, the set refuses the document as `bad-signature` on any machine from this release; absent, or carrying only signatures by keys not pinned, it changes nothing. With an ML-DSA key pinned, a document whose set has no signature verifying against it is refused as one whose minisign signature does not verify is: accepting it on minisign alone would be the weaker acceptance 0076 decision 3 forbids. The later entry replaces the earlier's "with none pinned, the set is not read" (`internal/lifecycle/ops/sync.go:572`, `:621`). |
| 67 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 6, the authority, the unlisted entry at 2026-12-10T19:23:02Z, and PR 6, review round 1, the entry at 2026-12-11T09:21:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **Re-pinning `sync.authority` starts a new watermark only when its minisign key changes; adding or removing its ML-DSA key clears the ref's tip alone. `config set` and `init --repair` re-pin alike.** A new minisign key is a new authority (RFC 0057 decision 27), and the watermark is kept under its ID. A changed ML-DSA key is the same authority: the applied document stays in force, and the next cycle reads again under the keys now pinned. The repair first kept the tip, and on a new minisign key the intervals too; both paths now call one function (`internal/lifecycle/ops/settings.go:810`, `:601`, `internal/lifecycle/ops/init.go:1141`). |
| 68 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 6, the authority, the unlisted entry at 2026-12-10T19:23:03Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 50 for the authority: `state key generate PATH` mints whichever of `PATH` and `PATH.mldsa65` is missing, and `state publish --key PATH` signs with both when both exist, writing the ciphertext, then its `.sigs`, then its `.minisig`.** An authority made before P3 gets its second key from the command that made its first, which refuses only when both exist. Stdout keeps the minisign public line, which scripts and every machine before 0.25 pin, and `--json` adds both typed lines. A pair is a document only once both signatures are there, and a prune removes a pair's `.minisig`, then its `.sigs`, then its ciphertext (`internal/cli/state.go:76-79`, `:88`, `internal/lifecycle/ops/state.go:301-305`, `:470`). *(Refined by decision 90.)* |
| 69 | `ASSUMED` | *(2026-12-11, from the root's replacement in 0.25.0, #695; see `logs/rfc-0078.md`, The root replaced, before 0.25.0, the unlisted entry at 2026-12-11T12:00:31Z; recorded as proposed on the author's ruling, 2026-12-11)* **A release that replaces the manager's post-quantum root carries no `SHA256SUMS.sigs`, so the release before it, which holds a set against the old root, still updates to it; the release after it is the first the new root signs.** The seed of the root 0.24.0 compiled in was lost before it signed anything. 0.24.0 refuses a present set none of whose ML-DSA-87 signatures verify against its root (`internal/adapters/managerfeed/signed/signed.go:239-242`), so a 0.25.0 signed by the new root would have stranded every 0.24.0 machine's `self-update`, which decision 4 exists to prevent. 0.25.0 went out checked by minisign alone, published by hand, since the `publish` workflow refuses a draft with no set (decision 56, `RELEASING.md:68`). A 0.24.0 machine reaches any later release through 0.25.0, with `self-update --to 0.25.0` first, since its default update takes the newest release, which it refuses (`CHANGELOG.md:114-117`). Once P4 requires a set this path closes, and a root lost then is what decision 15's transition statements would answer. |
| 70 | `ASSUMED` | *(2026-12-11, from P3's plan; see `logs/rfc-0078.md`, PR 7, the machine's writers: plan, the unlisted entry at 2026-12-11T13:14:51Z; recorded as proposed on the author's ruling, 2026-12-11)* **The signing record keeps `public_key` as the minisign line and holds the machine's ML-DSA-65 key in `pq_key`, one typed line; a retired key of either suite goes into `previous_keys` keeping its suite, both retired together. Installation schema 31.** `public_key` is what `VerifySignature`, the fleet row's `signing_key` and every older reader take as minisign's. One line, not a list: the machine has one post-quantum key, and P5 keeps machine statements on ML-DSA alone. A 0.25 manager refuses schema 31 rather than drop the field on its next write (decision 32, `internal/domain/installation.go:166`, `:193`). *(Superseded in part by decision 85: a rotation that moves no ML-DSA key retires none.)* |
| 71 | `ASSUMED` | *(2026-12-11, from P3's plan; see `logs/rfc-0078.md`, PR 7, the machine's writers: plan, the unlisted entry at 2026-12-11T13:14:52Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 45: `installation import` mints both keys and retires both of the predecessor's as `rebuild`; `init --repair` of an existing installation records an ML-DSA key it finds on disk and never mints one.** An import runs init's key step on a machine whose predecessor's keys did not travel (`internal/lifecycle/ops/recovery.go:471`). Minting in a repair would change the record outside the rotation; `doctor` names the rotation to a machine with no ML-DSA key, and to one whose recorded key's file is gone, which the rotation retires rather than forgets. A repair with no installation is a first `init`, and mints both (`internal/lifecycle/ops/init.go:881`). |
| 72 | `ASSUMED` | *(2026-12-11, from P3's plan; see `logs/rfc-0078.md`, PR 7, the machine's writers: plan, the unlisted entry at 2026-12-11T13:14:53Z; recorded as proposed on the author's ruling, 2026-12-11)* **Until the machine writes predicate v5, a v4 statement's `previous_keys` names the minisign predecessors only.** PR 7 lands as two pull requests, the key and then the statements, so `main` holds a machine with an ML-DSA key that writes v4 statements in between. v4's `previous_keys[].key` is minisign's, and decision 49 types it in v5 only, so no v4 statement carries a key of a suite v4 does not name (`internal/domain/attestation.go:332`). |
| 73 | `ASSUMED` | *(2026-12-11, from P3's plan; see `logs/rfc-0078.md`, PR 7, the machine's writers: plan, the unlisted entry at 2026-12-11T13:14:54Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 52: `ports.SuiteKeyRotator` mints, stages, activates and discards a suite signer's key, type-asserted on the machine's `SuiteSigner` as `SigningKeyRotator` is on its `Signer`.** Decision 52 keeps minting off `SuiteSigner`, so a caller that mints and rotates reaches the adapter's `Mint`, `StageKey`, `ActivateStagedKey` and `DiscardStagedKey` through a port of their own. A nil `SuiteSigner` is a build that signs with minisign alone, and mints and rotates the minisign key as before (`internal/ports/signer.go:103-107`). |
| 74 | `ASSUMED` | *(2026-12-11, from P3's plan; see `logs/rfc-0078.md`, PR 7, the machine's writers: plan, the unlisted entry at 2026-12-11T13:14:55Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 45: `doctor`'s `secrets.signing-identity-pq` warns an installation with a minisign key and no ML-DSA key to run `installation rotate-signing-key`, and judges the ML-DSA key on disk against the record as `secrets.signing-identity` judges the minisign key.** It warns, naming `init --repair`, of a key on disk the record lacks, and fails where the two disagree or the record names a key whose file is gone. A machine with no signing key at all is not warned: it has nothing to rotate yet (`internal/lifecycle/ops/doctor.go:767`). |
| 75 | `ASSUMED` | *(2026-12-11, from P3's build; see `logs/rfc-0078.md`, PR 7a, built, the unlisted entry at 2026-12-11T13:30:00Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 18: a rotation moves the ML-DSA key after the minisign key, in a step that aborts on failure, so a failure there leaves both new keys recorded for `--resume` to finish.** The two keys cannot move into place in one rename, and the minisign key's predecessor is gone once it moves, so one step that moved both and compensated would put the old record back over a machine already signing with the new minisign key. A failure moving the minisign key still puts both old keys back (`internal/lifecycle/ops/rotate.go:484-493`). *(Refined by decision 84.)* |
| 76 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entry at 2026-12-11T14:02:30Z; recorded as proposed on the author's ruling, 2026-12-11)* **While a signing-key rotation waits for `--resume`, a fresh rotation is refused and `init --repair` keeps the signing record it wrote.** `gateUnfinished` skips failed and interrupted records, so a fresh rotation took the stopped one's staged ML-DSA key for a new one, recording it as both current and retired; a repair recorded the key on disk over the one the rotation recorded; and a resume ran the stage step again. The stage step is now done once the record names a successor (`internal/lifecycle/ops/rotate.go:215-229`, `internal/lifecycle/ops/init.go:1146-1156`). *(Refined by decisions 80 and 83.)* |
| 77 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entries at 2026-12-11T14:02:31Z and 14:52:01Z, which propose it twice; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 32: `installation import` writes the imported record at this manager's schema, through its migrations.** It wrote the record at the export's own schema, 30 for an export from 0.25, with the ML-DSA key it gained on import, and a 0.25 manager reading 30 drops the key on its next write. The record is read back through the migrations before anything else reads it, and the key is set only after, so no write, an interrupted one included, holds the key at an older schema (`internal/lifecycle/ops/recovery.go:923-930`). |
| 78 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entry at 2026-12-11T14:02:32Z; recorded as proposed on the author's ruling, 2026-12-11)* **`signing.pq_key` is refused unless it is the key alone, `mldsa65:<base64>`.** The key parser trims space around a key, and `doctor` and the rotation compare `pq_key` as written, so a hand-edited key with space around it would read as another key than the one on disk (`internal/domain/installation.go:1551`). |
| 79 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entry at 2026-12-11T14:52:00Z; recorded as proposed on the author's ruling, 2026-12-11)* **A rotation that fails while staging its keys stops for `--resume` and discards nothing.** The stage step compensated, so a resume whose check could not read the current key discarded the staged keys the record names and ended `compensated`, which `--resume` does not continue. A failure while staging changes nothing in state, so the step aborts and the run stays resumable; a later step's failure still discards the staged keys through compensation, once the record step has put the old record back. The minisign key has rotated through this step since RFC 0028 P2, so this changes both keys' rotation (`internal/lifecycle/ops/rotate.go:325-335`). *(Refined by decisions 82 and 86.)* |
| 80 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entry at 2026-12-11T15:08:20Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 76: whether a rotation waits for `--resume` is read from the journal, and a journal that cannot be read stops a repair and a fresh rotation.** Both read a journal they could not read as one that held none, so a repair rewrote the record from disk and a fresh rotation ran over the stopped one. The lookup is `latestResumable`, beside `findResumable`, which keeps its refusal for `--resume` (`internal/lifecycle/ops/apply.go:1837-1840`). |
| 81 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entry at 2026-12-11T15:08:21Z; recorded as proposed on the author's ruling, 2026-12-11)* **A rotation an older manager stopped is finished by `--resume` as that manager planned it.** 0.25 journals a rotation's three steps, and the engine resumes only a journal whose step list matches the plan, which now has a fourth, the ML-DSA move; with decision 76's refusal, an upgraded machine could neither resume nor start one. A resume plans the step list its journal names: without the ML-DSA step, the minisign key's alone, and the next rotation gives the machine its ML-DSA key. The engine's rule is unchanged (`internal/lifecycle/ops/rotate.go:114-123`). |
| 82 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review, the unlisted entry at 2026-12-11T15:26:26Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 79: a resumed rotation that fails moving its keys stops for `--resume` again; it never ends compensated.** A resume whose keys the record already names stages and records nothing, so a failed minisign move compensated nothing, kept the staged keys, and ended `compensated` with state naming keys not in place. A resume's minisign move now aborts, and `--resume` tries it again; a fresh rotation's failed move still puts both old keys back. As with decision 79, this changes both keys' rotation (`internal/lifecycle/ops/rotate.go:321-324`). |
| 83 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review of 7a479de, the unlisted entry at 2026-12-11T19:09:32Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 76: `init --repair` writes no signing key while a rotation waits for `--resume`.** It asked whether a rotation waits only when it wrote the record, after `EnsureKey` had minted a key in place of a lost one, which is neither key the rotation names, and a journal it could not read stopped it with that key already written. It now asks before any key is written, and a waiting rotation keeps its key files as they are; a resume whose old key file is gone lets the record say whether its keys are staged (`internal/lifecycle/ops/init.go:825-826`). |
| 84 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review of 7a479de, the unlisted entry at 2026-12-11T19:09:33Z; recorded as proposed on the author's ruling, 2026-12-11, who ruled the same day that a stopped rotation whose staged key is lost gets a way to be abandoned, which a later row records)* **Refines decision 75: a rotation's move holds only when the key in place is the one installation state records; a rotation whose staged key is lost stays stopped.** Moving a staged key whose file is gone is a no-op that reported success, so a resume whose staged key was lost called the rotation finished, with the old key in place and the record naming the new one. Each move now checks the key in place against the record and stops the rotation otherwise: the recorded successor's private half is gone, and no command stages a recorded key again (`internal/lifecycle/ops/rotate.go:518-520`). *(Superseded in part by decision 94: a rotation whose staged key is lost is ended by `--abandon`.)* |
| 85 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review of 7a479de, the entry on decision 18 at 2026-12-11T19:09:34Z; recorded as proposed on the author's ruling, 2026-12-11)* **Supersedes decision 18 in part, and decision 70's "both retired together": a rotation whose plan moves no ML-DSA key leaves the recorded one current and retires none.** A plan without the ML-DSA move, in a build with no ML-DSA rotator, retired the recorded ML-DSA key and recorded none in its place, though the key stayed on disk. The two keys rotate together only where the build can move both (`internal/lifecycle/ops/rotate.go:443-445`). |
| 86 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review of 7a479de, the unlisted entry at 2026-12-11T19:09:35Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 79: a rotation's rollback keeps the staged keys installation state still names.** When putting the old record back failed, the stage step's rollback still discarded the staged keys, so state named keys nobody held (`internal/lifecycle/ops/rotate.go:395-397`). |
| 87 | `ASSUMED` | *(2026-12-11, from #698's review; see `logs/rfc-0078.md`, PR 7a, review of 7a479de, the unlisted entries at 2026-12-11T19:09:36Z and 19:52:00Z, attempt 2, whose proposal replaced the first's; recorded as proposed on the author's ruling, 2026-12-11)* **A fresh rotation stages no key once a journal write of its run has failed.** The engine takes a failed journal write as a warning, so a rotation the journal did not hold could stop after the minisign move with nothing for `--resume` to find; and a record read back shows that the journal took it, not that its file was flushed. The engine keeps the first journal write of a run that failed, and a fresh rotation checks it before it stages a key, which covers a refused write and a failed flush alike. The directory syncs after the flush stay best-effort, as they are everywhere, so a record lost with its file's directory entry is not caught (`internal/infra/state/state.go:660-664`, `internal/infra/atomicfs/atomicfs.go:156-163`). Every other operation still takes such a failure as a warning: only this one's record can finish it (`internal/lifecycle/engine/engine.go:700-701`, `internal/lifecycle/ops/rotate.go:530-531`). |
| 88 | `ASSUMED` | *(2026-12-12, from #708; see `logs/rfc-0078.md`, PR 7b, the statements: plan, the unlisted entry at 2026-12-11T20:36:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 49: a statement's set is signed by the ML-DSA key on disk, and `signing_keys` names that key. A key installation state does not record is warned of and still signs, as the minisign key is; a machine with no ML-DSA key signs with minisign alone and writes no set.** A document must not name a key other than the one that signed it, and repairing the record is `init --repair`'s (RFC 0028). The minisign key already followed this rule (`signingKeyForDocument`); the ML-DSA key's is `pqKeyForDocument`, which every writer of a set asks (`internal/lifecycle/ops/attest.go:220-243`). |
| 89 | `ASSUMED` | *(2026-12-12, from #708; see `logs/rfc-0078.md`, PR 7b, the statements: plan, the unlisted entry at 2026-12-11T20:36:01Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 47: `facts.age.sigs` takes the row's gate, `AuthorityFleetSchema()` 9 or more, and is signed at publish over the kept ciphertext, as the row's set is.** Decision 47 named no gate for the facts' set. An authority before P1 lists every key under `fleet/` as a row, as it listed `facts.age` before #622 (decision 37), so the facts' set waits for the same statement. The kept pair's format does not change, and an authority that comes to state 9 gets the facts' set at the next publish rather than the next facts run (`internal/lifecycle/ops/fleet_publish.go:185-194`). |
| 90 | `ASSUMED` | *(2026-12-12, from #708; see `logs/rfc-0078.md`, PR 7b, the statements: plan, the unlisted entry at 2026-12-11T20:36:02Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 68 for the machine: a statement, a row and the facts are written as the artifact, its `.sigs`, then its `.minisig`, and removed in the reverse order. `attest push` counts a statement missing from a target that lacks a set this machine holds, and sends it again.** A reader then never meets a minisign signature whose set is still to come. A local prune removes the `.minisig`, the set, then the statement, as #703 removes them from a target. A resume that files its statement again with no set removes the set beside the earlier one, as it removes the earlier `.minisig` (`internal/lifecycle/ops/attest.go:142-143`, `:152-170`, `internal/lifecycle/ops/attest_push.go:455-463`, `internal/lifecycle/ops/attest_prune.go:395-399`). *(Refined by decisions 93 and 99.)* |
| 91 | `ASSUMED` | *(2026-12-12, from #708; see `logs/rfc-0078.md`, PR 7b, the statements: plan, the unlisted entry at 2026-12-11T20:36:03Z; recorded as proposed on the author's ruling, 2026-12-12)* **`support bundle` writes the archive's `.sigs` when the machine has an ML-DSA key, and reports it as `signature_set_path`, beside `signature_path`; its summary names the set as a third file to send.** A vendor's `support inspect` judges the set when it is beside the archive (decision 59) (`internal/lifecycle/ops/support.go:135-138`, `:544`). |
| 92 | `ASSUMED` | *(2026-12-12, from #708; see `logs/rfc-0078.md`, PR 7b, built, the unlisted entry at 2026-12-11T20:49:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **A machine's publish deletes no set it no longer writes; a stale set refuses the row only under a roster that would refuse it anyway.** A publish writes no set when the machine lost its ML-DSA key or its authority came to state less than 9, and leaves the set an earlier publish wrote, as it leaves a `.minisig` it no longer writes: a fleet credential is never asked to delete. A reader judges the stale set against the new bytes, so a roster naming the machine's ML-DSA key refuses the row as unverifiable where it would refuse it as missing its set, and a roster naming none notes it unverified. The next publish with a set replaces it (`internal/lifecycle/ops/fleet_publish.go:325`). |
| 93 | `ASSUMED` | *(2026-12-12, from #708's review; see `logs/rfc-0078.md`, PR 7b, review, the unlisted entry at 2026-12-12T00:06:40Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 90: a push deletes nothing. A set or `.minisig` a resumed statement no longer has stays on the target, beside bytes it does not sign, until the remote prune removes the statement.** A resume that files its statement with no set, because the ML-DSA key went missing or could not sign between the attempts, removes the earlier set on this machine, so the machine's own copy, which `attest verify` reads, is right; a verifier of the target's copy meets a set over other bytes and refuses it. Only the remote prune deletes from a target, under its own setting (RFC 0082 decision 11). Deleting on push would change what a push credential needs, and a credential that refuses deletes would warn on every such push (`internal/lifecycle/ops/attest_push.go:94-104`). |
| 94 | `ASSUMED` | *(2026-12-12, from #706; see `logs/rotation-abandon.md`, the build, the unlisted entry at 2026-12-11T20:38:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **Supersedes decision 84 in part: a rotation that stopped is ended by `installation rotate-signing-key --abandon`, an operation of the rotation's type journaled with `abandons: <id>`. It supersedes the stopped rotation for `--resume` and for the guards on a fresh rotation and on `init --repair`; the stopped record gains `abandoned_by`, and ends failed if it was left running.** The author ruled on 2026-12-11 that a rotation whose staged key is lost needs a way to end, where decision 84 left it stopped for good. `--resume` and both guards take the newest record of the type, so once the abandonment succeeds none of them sees a rotation waiting. It is journaled and attested as the rotation is, so the signing record still changes only through the rotation's operation (decision 45). `--resume` refuses an abandonment, and `--abandon` finishes one that failed by following `abandons` to the rotation (`internal/lifecycle/ops/apply.go:1849`, `internal/lifecycle/ops/rotate.go:74-75`, `internal/lifecycle/ops/rotate_abandon.go:46`). *(Refined by decision 96.)* |
| 95 | `ASSUMED` | *(2026-12-12, from #706; see `logs/rotation-abandon.md`, the build, the unlisted entry at 2026-12-11T20:38:01Z; recorded as proposed on the author's ruling, 2026-12-12)* **An abandoned rotation keeps each new key that moved into place, its predecessor retired. For a key that never moved, the predecessor the rotation retired is current again and out of `previous_keys`, and the successor is dropped, never having signed. The staged keys are discarded, and a key on disk that is neither is `init --repair`'s.** A successor moved when the key on disk is the recorded one or the journal says its move succeeded; it may have signed, so it stays. A key the rotation did not plan to move, as in a minisign-only rotation (decision 85), is not touched, and nothing lost is recovered (RFC 0028 decision 7, `LOCKED`) (`internal/lifecycle/ops/rotate_abandon.go:224-271`). |
| 96 | `ASSUMED` | *(2026-12-12, from #706's review; see `logs/rotation-abandon.md`, review of ed7efe3b, the unlisted entry at 2026-12-12T00:20:00Z, attempt 2; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 94: an abandonment a killed process left running is closed as failed by the next `--abandon`, under the deployment lock, before that one is gated.** It held back its own retry, since the gate on unfinished operations excluded only the rotation it ends and `--resume` refuses an abandonment. The deployment lock proves the killed process gone, so the gate is asked under it; other unfinished operations still block (`internal/lifecycle/ops/rotate_abandon.go:79-87`). |
| 97 | `ASSUMED` | *(2026-12-12, from #707; see `logs/repair-retires-key.md`, the build, the unlisted entry at 2026-12-11T20:48:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **A key `init --repair` replaces in the signing record, of either suite, is kept as the newest entry of `signing.previous_keys`, with `reason: repair` and the time, minisign's first. A repair that records the key already recorded, or that a rotation waiting for `--resume` keeps from writing (decision 83), retires none.** The author ruled on 2026-12-11 that a replaced key is kept as retired, with a new reason. RFC 0028 names `rebuild` and `rotation`, and its repair path wrote the found or minted key over the recorded one, so what the old key signed stopped verifying as this installation's; kept, it verifies as a predecessor's signature (RFC 0028 decision 10). A key is replaced when its file was lost and a new one minted, minisign's alone since a repair mints no ML-DSA key (decision 45), or when the file on disk holds another key (`internal/domain/signing.go:60-64`, `internal/lifecycle/ops/init.go:1148`). |
| 98 | `ASSUMED` | *(2026-12-12, from #707; see `logs/repair-retires-key.md`, the build, the unlisted entry at 2026-12-11T20:48:01Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 32: the `repair` reason shares installation schema 31's bump, unreleased when it was added; a manager before 31 refuses the record by its schema, never by the reason.** A manager that does not know `repair` would refuse a record holding it as an unknown reason. 0.25.0 reads 30 and refuses 31 by its number, as decision 32 settled for the typed keys (`internal/domain/installation.go:164-168`, `:243`). |
| 99 | `ASSUMED` | *(2026-12-12, from #731; see `logs/rfc-0078.md`, "#731, a set that links to nothing", decision 90's entry at 2026-12-12T01:10:13Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 90: only a set that does not exist is none. A set this machine cannot read, a link to nothing included, counts its statement missing from a target that lacks one, and the push fails for that target with the reason, as `attest verify` refuses it (decisions 23 and 59).** Decision 90 has `attest push` send a set again when this machine holds one, without saying what holding one is, and #708's review read a `.sigs` that links to nothing as none: the statement counted whole on a target without a set, and the push said it was already there, while `attest verify` refused the same link. #728 gave a `.minisig` the same reading under decision 23 (`internal/lifecycle/ops/attest_push.go:96-99`, `:390-391`, `internal/lifecycle/ops/attest_verify.go:277-279`). |
| 100 | `ASSUMED` | *(2026-12-12, from #734, for #722; see `logs/fleet-row-identity.md`, the build, the entry on RFC 0076 decision 2 at 2026-12-12T14:05:00Z and the unlisted entry at 14:10:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **A reader trusts a row's identity object as far as it trusts the row: the identity's sha256 must be the row's `identity_digest`, and nothing else about it is checked. Signatures beside the identity are the writer's choice; no reader requires them.** #722 moves a row's `signing_key`, `signing_keys` and `age_recipient` into an identity object beside it, `identity.json`, written only when it changes and named by the row's `identity_digest`, and has it written with its signatures without saying which a reader needs. A reader reads the identity only through a row, and the row's signature, checked against the roster's key (RFC 0026 decision 6b), covers the digest, so a signature of the identity's own adds nothing a reader checks. 0.25.0 reads schema 9 with the keys inline, so the identity object and the heartbeat are schema 10, and under RFC 0076 decision 2 this manager reads schema 10 and states it, and writes 9 as before; the writers follow in a later release (`internal/domain/fleet.go:57`, `:66`, `internal/lifecycle/ops/fleet_list.go:780`). |
| 101 | `ASSUMED` | *(2026-12-12, from #734, for #722; see `logs/fleet-row-identity.md`, the build, the unlisted entry at 2026-12-12T14:12:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **A row that names an identity is read with it or not at all: an identity missing, unreadable, of a newer schema, or not the row's digest makes the row a problem, as a forged row is. A row's keys come from its identity whenever it names one, and keys inline beside it are not read.** Neither #722 nor #723 says what a reader does with a row whose identity it cannot read or whose digest does not match, nor with keys inline beside an `identity_digest`. The facts beside a row are the nearest rule: they are used only when they are the digest the row names (RFC 0057 decision 28). A row without its keys cannot be encrypted to, and `state publish` refuses one with no age recipient (`internal/lifecycle/ops/fleet_list.go:751-757`, `internal/lifecycle/ops/state.go:227`). |
| 102 | `ASSUMED` | *(2026-12-12, from #734, for #723; see `logs/fleet-row-identity.md`, the build, the unlisted entry at 2026-12-12T14:15:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **A row that states a heartbeat is stale only once it is older than both the reader's threshold and the heartbeat. A heartbeat that does not parse as a duration of at least `MinFleetInterval` is not read.** #723 has readers judge staleness by `published_at` plus the heartbeat rather than by the fleet interval, but no reader judges by the interval: `fleet ls` and `state facts` call a row stale past a threshold the reader picks, a day by default. A heartbeat longer than that threshold would mark a healthy machine stale between its heartbeats; a shorter one changes nothing (`internal/domain/fleet.go:1130-1143`, `internal/lifecycle/ops/fleet_list.go:50`). |

## 12. Phasing

- **P1 — readers (G2).** Typed keys, `SetChecker` on `crypto/mldsa`, `.sigs`
  fetched and verified when present, coverage reported, read bounds, the `go`
  directive (row 5), and the measurement of §10. Can ship with 0077 P1.
- **P2 — the manager root (G3).** Offline ML-DSA-87 key, compiled in beside
  `morzer.pub`, fingerprint published (rows 4, 12). In the release after P1, or
  with it if P1 is ready; nothing else waits on it except P4's `manager` row.
- **P3 — dual signatures (G4).** Release CI behind an approval gate;
  `release sign`; `release index`; the machine's second key, rotation, the
  installation schema bump, attestation v5, roster schema 2, the fleet row's
  bound; the authority's second key.
- **P4 — required, per purpose (G5).** Each owner's switch (§5.4), the
  `release` floor (§5.5), and the `manager` requirement in a release once the
  root has been compiled in for at least one release cycle.
- **P5 — independent family and retirement (G6).** SLH-DSA where row 7 allows,
  and the minisign lanes retired or kept archive-only.
