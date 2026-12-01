# authority-proxy · #492, `--proxy` for the authority's commands

On branch `authority-proxy` from `main` at `0279b3a2`. Implements #492: the
commands an authority runs against a target, `state publish`, `state ls`,
`state facts` and `fleet ls` among them, connect directly, so the object store
sees the authority's own address on every round once the machines reach it
through proxies (#465, RFC 0066). No RFC governs it beyond RFC 0066's proxy
rules; the decisions it needs were put to the author with the plan and ruled
on 2026-12-02.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-02

1. A repeatable `--proxy` on `state publish`, `state ls`, `state facts`,
   `fleet ls`, and every other command that reaches a target with `--target`
   and `--credentials-file`, with the backup readers' semantics: tried in
   order, never direct, `socks5h://`, `socks5://` or `http://`, through the
   shared `proxydial`.
2. Logins: `--proxy-credentials-file <path>`, repeated once per `--proxy`, each
   holding `user:password`, empty for none, so `/proc/self/fd/N` keeps a
   password out of argv.
3. `--json` names the proxy that carried a request by its position, never its
   address.

### Decisions this plan needs

1. Which commands. Lean: every command that takes `--target` with
   `--credentials-file`, enumerated in the build.
2. The login file. Lean: `user:password` on one line.
3. Pairing. Lean: as many `--proxy-credentials-file` as `--proxy`, or none;
   anything else refused.
4. Without `--proxy`. Lean: the direct path unchanged, honouring `HTTPS_PROXY`
   as the store's does.

### Rulings, 2026-12-02

The author ruled "record leans" on 2026-12-02, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:27:42Z
attempt: 1
claim: the authority's commands reach a target directly whatever proxies the machines use, so the store's log names the authority's own address on every round
evidence: internal/cli/state.go:142
action: decided
proposal: ASSUMED — every command that reaches a target with --target and --credentials-file takes a repeatable --proxy with RFC 0066's rules, tried in order and never direct; --proxy-credentials-file, one per --proxy or none, each user:password on one line, an empty file for no login; --json names the proxy by position, never its address; without --proxy the direct path is unchanged
```

**Drift count: 0.**
