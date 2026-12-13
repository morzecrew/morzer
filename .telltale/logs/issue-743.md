# issue-743 · compose log lines with NUL bytes before their instant

On branch `fix-compose-log-nul-stamp` from `main` at `521be6c0`, executing
[#743](https://github.com/morzecrew/morzer/issues/743) directly, its option 3:
the manager tolerates the NULs, and the contract suite reports each line that
had them. RFC 0021 governs `morzer logs`. Its decision table has no grade
column, so its rows are read as `LOCKED`.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## The parse

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T16:06:34Z
attempt: 1
claim: the port frames a line as `<container><spaces>| [<RFC 3339 instant> ]<text>`, and real Compose sometimes writes two NUL bytes between the `| ` and the instant, seen three times in CI since 2026-12-07; the parser then fails to read the instant, so the `--json` record has no `ts` and its text starts with the NULs and the instant. Built: the parser drops NUL bytes at the start of the text after the `| ` and nowhere else
evidence: internal/lifecycle/ops/inspect.go:317 — the drop; test/suite/inspect_test.go:206 — TestARecordDropsTheNULBytesComposeSometimesPutsBeforeItsInstant, red on main (no instant, text "\x00\x002026-12-12T15:47:34.493735008Z started on :8080"), green with the drop
action: decided
proposal: ASSUMED — "A framed line's leading NUL bytes, which Docker Compose sometimes writes before the instant (#743), are dropped before the instant is parsed. A NUL anywhere else in a line is the container's own and is kept. The runtime contract suite reads a line the same way and reports each that had them, in the job summary where CI provides one."
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T16:06:34Z
attempt: 1
claim: the human stream of `morzer logs` and the console's logs panel are the runtime's bytes unchanged, and they never ask for an instant; NUL bytes have been seen only before one. Dropping them there would change a stream RFC 0021 §13 keeps in the runtime's own layout, to fix a case not seen in it. Built: neither changes
evidence: internal/cli/inspect.go:191 — the human stream, copied byte for byte; internal/lifecycle/ops/inspect.go:198 — instants asked for only by the structured form; .telltale/specs/0021-into-the-running-deployment/design.md:500 — the human stream does not ask for timestamps
action: decided
proposal: ASSUMED — "The human stream and the console's logs panel stay as the runtime wrote them, NUL bytes included. They ask for no instant, and the NULs of #743 have been seen only before one; if they appear there, that is a new finding."
```

```divergence
decision: RFC 0021 D-9
grade: LOCKED
kind: resolved
at: 2026-12-12T16:06:34Z
attempt: 1
claim: `logs --json` still streams one object per line through the same encoder; the change only lets a record carry the `ts` its line had
evidence: internal/cli/inspect.go:171 — one record per line, unchanged
action: decided
```
