# issue-726, parts 2 and 3 · a git publish's pack, compressed documents, and `fleet forget`

On branch `feat-fleet-thin-pack-forget` from `main` at `795cf6d1`, executing
parts 2 and 3 of [#726](https://github.com/morzecrew/morzer/issues/726), and
the `fleet forget` its part 1 asks for, on the author's approval of
2026-12-12. Parts 1 and 4 shipped in #738, logged in
[issue-726.md](issue-726.md). The issue and that approval are the spec. The
rows that govern: RFC 0069 decisions 3, 13, 14 and 21 (the git target), RFC
0057 decisions 3 and 20 (a document's encryption and its 1 MiB bound), RFC
0076 decisions 2 and 3 (`LOCKED`: readers before writers, unknown is not
plaintext), RFC 0026 decisions 2 and 8 (`LOCKED`: the reader cannot act, no
new state) and RFC 0034 row 18 (what a removal deletes, and in what order).

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

Files touched, one line each:

- `internal/adapters/target/gitrepo/pack.go`: `buildCommit` leaves out of the
  pack every blob the leased tip already holds.
- `internal/adapters/target/gitrepo/gitrepo.go`: `PutObjects` hands the push
  the files the tip holds, and a write that leaves no file deletes the ref.
- `internal/adapters/target/gitrepo/remote.go`: `push` names those blobs, and
  sends a deletion with no pack.
- `internal/adapters/target/gitrepo/pack_internal_test.go`: the pack holds only
  what the tip lacks.
- `test/suite/git_target_test.go`: the server records each request's size; a
  publish with unchanged facts pushes less than the facts; an emptied ref is
  gone.
- `internal/lifecycle/ops/sync.go`, `change_document.go`: after decrypting, a
  plaintext that starts with zstd's magic is decompressed, held to 1 MiB.
- `test/suite/sync_test.go`: a compressed document applies; one past 1 MiB,
  and one that does not decompress, are refused as invalid.
- `internal/lifecycle/ops/fleet_forget.go` (new), `remove.go`: `fleet forget`,
  sharing `installation remove`'s keys and order.
- `internal/cli/fleet.go`: the command.
- `test/suite/fleet_forget_test.go` (new): one test per refusal and branch.
- `pages/docs/reference/fleet.md`, `objects-on-a-target.md`,
  `desired-state.md`, the command index, `CHANGELOG.md`.

Governing rows, for the non-trivial choices:

- The thin pack: RFC 0069 decisions 3 (one parentless commit), 13 and 21 (the
  lease on the tip read). The blobs left out are those of the tip the push
  leases, so a push the lease admits lands where they are reachable.
- Chaining commits: RFC 0069 decision 3 (`ASSUMED`) says no history, for the
  reason that a state ref with history keeps every document for the life of
  the repository. Kept; see the entry below.
- The reader: RFC 0076 decision 2 (`LOCKED`) puts the reader a release before
  any writer, and decision 3 (`LOCKED`) refuses a plaintext that claims zstd
  and does not decompress, rather than parse it as it stands. RFC 0057
  decision 20 bounds the document at 1 MiB after decryption, so after
  decompression too.
- `fleet forget`: RFC 0034 row 18's keys and order, the row in a call of its
  own first; RFC 0026 decision 2 (`LOCKED`), since the command acts on a
  target and on no machine; decision 8 (`LOCKED`), since it keeps nothing.

Decisions the plan needs that the spec does not settle:

1. How `fleet forget` names the row, and what it refuses. The approval
   delegates it: decided below.
2. Locking, attestation and `--json` for `fleet forget`. Delegated: decided
   below.
3. What a git target does when a write deletes the last file under a ref.
   Not delegated, and load-bearing for `fleet forget` and `installation
   remove` on git: decided below as an unlisted row.

One undelegated gap, under the gate of three.

## Part 2, the git target's pack

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:52:30Z
attempt: 1
claim: no row says what a git write's pack carries, and each publish packed every file of the ref, so a publish whose facts did not change sent the facts and their signatures again. The pack now leaves out every blob the tip the push leases already holds, the files this command read at that tip, so the repository has them reachable from the ref the lease names, and a push the lease refuses lands nothing. Trees and the commit always go, since the row changes with every publish. No delta against the tip's blobs: go-git's encoder deltas only within a pack, and a row is about 4 KB. Measured with git's own server, a facts row signed with both keys, the facts unchanged and the row and its signatures new, the bytes pushed per publish round: 1 row 11 370 on main and 7 357 here, 10 rows 119 124 and 81 152, 100 rows 1 206 432 and 809 417, about 32 % less, all of it the facts and their signatures; larger facts save more. The fetch before the write is unchanged
evidence: test/suite/git_target_test.go:693 — TestAGitWriteSendsOnlyWhatItsTipLacks, red on main: the second publish pushed 66 169 bytes over 64 KiB of facts its tip held; internal/adapters/target/gitrepo/pack.go:244 — buildCommit takes the tip's files; internal/adapters/target/gitrepo/pack.go:263 — a held blob is left out; internal/adapters/target/gitrepo/gitrepo.go:351 — PutObjects hands the push the files it read at the tip it leases
action: decided
proposal: ASSUMED — "A write's pack leaves out every blob the tip it leases holds, as this command read it: the repository holds them, reachable from that tip, and a push the lease refuses lands nothing. Trees and the commit always go."
```

```divergence
decision: RFC 0069 D-3
grade: ASSUMED
kind: resolved
at: 2026-12-12T20:53:00Z
attempt: 1
claim: the issue offers chaining each commit to the one before, so the server can delta them. Not built, and decision 3 stands: a chain keeps every row, facts and document ever pushed reachable for the life of the repository, about 8 760 commits a year for one machine publishing hourly, where a parentless commit leaves the one it replaced for the host's gc. Nothing on the wire would shrink: the pack already leaves out what the tip holds, a depth 1 fetch reads one commit either way, and older managers, which walk only the tip's tree, read both. The lease names the tip as before. Server-side deltas are the host's storage, not this manager's
evidence: .telltale/specs/0069-a-git-repository-a-machine-syncs-and-publishes-through/design.md:600 — decision 3, no history, and why; internal/adapters/target/gitrepo/pack.go:244 — still one parentless commit; internal/adapters/target/gitrepo/remote.go:300 — fetchRefs, depth 1
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:53:30Z
attempt: 1
claim: no row says what a git write that deletes the last file under a ref does; it pushed a commit of an empty tree, so a removed installation's fleet ref stayed, listed and fetched by every `fleet ls`, and named in every v0 advertisement. A write that leaves no file now deletes the ref, on the same lease as any write: refused, naming the moved ref, if another writer moved it since the read. A deletion carries no pack. A later write makes the ref again. A host that protects the ref must let the credential delete it, as it lets it replace it
evidence: test/suite/git_target_test.go:729 — TestAGitWriteThatLeavesNoFileDeletesTheRef, red on main: the emptied ref was still there; internal/adapters/target/gitrepo/remote.go:415 — no files, a deletion with no pack
action: decided
proposal: ASSUMED — "A write that leaves no file under a ref deletes the ref, leased on the tip it read as every write is. A host that protects fleet or state refs lets the credentials that write them delete them too."
```

**Drift count: 0.**

## Part 3, the reader of compressed documents

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:54:30Z
attempt: 1
claim: no row says a desired-state document's plaintext may be compressed. A machine now reads one whose decrypted plaintext opens with zstd's magic, `28 b5 2f fd`, as the frame's content, and any other as it is, so every document written today still reads; no YAML document opens with those bytes, since 0xb5 starts no character in UTF-8. The content is held to 1 MiB, decision 20's bound after decryption, whatever the frame declares, and so is the window it asks the decoder for. A document that opens with the magic and does not decompress, or decompresses past the bound, is refused as invalid at `parse`, as a document that does not parse is, and its row says so. The reader is in ParseDesiredState, the one place a decrypted document is read
evidence: test/suite/sync_test.go:341 — TestACompressedDocumentApplies, red on main: the document was refused as invalid; test/suite/sync_test.go:394 — the refusals past 1 MiB and cut short; internal/lifecycle/ops/change_document_test.go:316 — TestACompressedDesiredStateDocumentReadsWithinItsBound, one frame, a stream, the bound by content and by window; internal/lifecycle/ops/change_document.go:120 — decompressedDocument; internal/lifecycle/ops/change_document.go:147 — read before the document is parsed
action: decided
proposal: ASSUMED — "A machine reads a desired-state document whose plaintext is a zstd frame as the frame's content, held to 1 MiB with the window it asks for, and any other plaintext as it is. One that opens as zstd and does not decompress within the bound is refused as invalid. Authorities write compressed documents only to machines whose manager reads them."
```

```divergence
decision: RFC 0076 D-2
grade: LOCKED
kind: resolved
at: 2026-12-12T20:55:00Z
attempt: 1
claim: touched the governed area and honored it: this ships the reader alone. `state publish` still encrypts the document as it is, so no authority writes a compressed document until a release after the one carrying this reader, and then only to a machine whose row names a manager that reads it, as #734 did for #722 and #723
evidence: internal/lifecycle/ops/state.go:261 — the writer encrypts the plaintext unchanged; internal/lifecycle/ops/change_document.go:120 — the reader
action: decided
```

```divergence
decision: RFC 0076 D-3
grade: LOCKED
kind: resolved
at: 2026-12-12T20:55:30Z
attempt: 1
claim: touched the governed area and honored it: a plaintext that opens as zstd and does not decompress, or decompresses past the bound, is refused and never parsed as it stands; one that does not open as zstd is read as every document has been read
evidence: internal/lifecycle/ops/change_document_test.go:316 — cut short and the magic alone are refused; internal/lifecycle/ops/change_document.go:120 — decompressedDocument
action: decided
```

**Deliberately not built:** the writer. `state publish` compressing the
plaintext before age, only for a machine whose row's `manager_version` is at
or past the release that carries this reader, waits for that release (RFC 0076
decision 2). #726 stays open for it.

**Drift count: 0.**

## `fleet forget`

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:57:00Z
attempt: 1
claim: #726 asks for `fleet forget <inst>`, the authority's way to remove a gone machine's objects that RFC 0034 row 18 leaves to a separate command, and no row says how it names them or what it refuses. Built as `morzer fleet forget <installation-id> --product <product> --target <url>`, the three things a key names, with `state facts`' credential and proxy flags; both flags required, since a forget aimed by a default could reach the wrong target. It deletes the row in a call of its own, then its `.sigs` and `.minisig`, the facts with theirs and the identity object, the keys and order of `installation remove`, now one list both use. Not best effort: a target that refuses fails the command, naming what stays. It refuses, unless `--force`: an installation of that id on this machine, whose next publish would put the row back and whose own removal deletes it; a row whose `published_at` is within `--stale-after` (default 24h, `fleet ls`'s), a machine that still publishes, or a mistyped id; and a row it cannot read for any reason but its absence, as a write-only credential, since it cannot tell then whether a machine still publishes. The row is read unverified, and only to refuse. A row absent, or one whose `published_at` does not read, is what a crash or a stray publish leaves, and is forgotten. `--dry-run` deletes nothing and lists the keys
evidence: .telltale/specs/0034-removing-an-installation/design.md:309 — row 18, the keys, the order, and the separate command; internal/lifecycle/ops/remove.go:278 — forgetFleetRow, the keys and order shared; internal/lifecycle/ops/fleet_list.go:50 — DefaultFleetStaleAfter; internal/cli/state.go:381 — state facts names an installation by --product and --installation on a --target
action: decided
proposal: ASSUMED — "`fleet forget <installation-id> --product --target` deletes one installation's row, in a call of its own, then the rest RFC 0034 row 18 names. It refuses, unless `--force`, an installation of that id on this machine, a row published within `--stale-after`, and a row it cannot read. A target that refuses fails it."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:57:30Z
attempt: 1
claim: no row says whether `fleet forget` locks, attests or prints JSON. It takes no lock: nothing on this machine changes, a git target leases the tip each delete read, and on an object store a publish racing it is a machine its guard took for live. It attests nothing: a statement attests an operation journalled on an installation, the authority may have none, and a journal of its own would be new state on a machine RFC 0026 decision 8 keeps stateless. The target is the record: the objects are gone, or a git host keeps the deletion in its log. `--json` prints the target, product, installation, the row's `published_at` as it read it, and the keys deleted or, on a dry run, to delete
evidence: internal/lifecycle/ops/remove.go:233 — a removal's attestation is filed on the installation's journal; .telltale/specs/0026-fleet-as-a-read-model/design.md:206 — decision 8, no new state
action: decided
proposal: ASSUMED — "`fleet forget` takes no lock and files no statement: nothing on this machine changes, and the authority keeps no journal. `--json` reports the target, the installation, the row's `published_at` as read, and the keys."
```

```divergence
decision: RFC 0026 D-2
grade: LOCKED
kind: resolved
at: 2026-12-12T20:58:00Z
attempt: 1
claim: touched the governed area and honored it: `fleet forget` acts on no machine. It deletes one installation's objects from a target, one installation a call, no fan-out, and refuses a row its machine still publishes; a live machine it was forced over republishes at its next publish. The reader, `fleet ls`, still reads only, and `fleet`'s help says the third verb acts on a target, never on a machine
evidence: .telltale/specs/0026-fleet-as-a-read-model/design.md:198 — decision 2; internal/cli/fleet.go:16 — the verbs, and what none does
action: decided
```

```divergence
decision: RFC 0026 D-8
grade: LOCKED
kind: resolved
at: 2026-12-12T20:58:30Z
attempt: 1
claim: touched the governed area and honored it: neither the thin pack nor `fleet forget` keeps anything. The pack's held blobs are the snapshot this command read, in memory for the command, and `fleet forget` reads the row, deletes, and writes nothing on this machine
evidence: .telltale/specs/0026-fleet-as-a-read-model/design.md:206 — decision 8; internal/adapters/target/gitrepo/gitrepo.go:351 — the snapshot this command read
action: decided
```

**Drift count: 0.**

## Review of #748

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T21:39:30Z
attempt: 2
claim: a ref an older manager's removal had emptied, a commit of an empty tree, was never deleted: a delete of absent keys left its files as they were, and an unchanged write does nothing. An unchanged write over a ref that holds no file now deletes it, on the same lease
evidence: test/suite/git_target_test.go:770 — TestAGitRefLeftEmptyIsDeletedByTheNextDelete, red before: the empty ref stayed; internal/adapters/target/gitrepo/gitrepo.go:343 — unchanged is done unless the ref holds no file
action: decided
proposal: ASSUMED — "Amends the row above: a write that leaves no file under a ref deletes the ref, one that already held none included."
```

**Drift count: 0.**

**Deliberately not applied:** closing the window between `fleet forget`'s read
of the row and its delete on an object store. A machine silent past
`--stale-after` that publishes inside that window loses the row and facts it
just wrote; its next publish writes the row again, and an object store gets
unchanged facts again within the hour (#721). Closing it needs a conditional
delete, which `ports.ObjectStore` does not offer. On git the lease closes it:
a delete over a ref that moved is refused.
