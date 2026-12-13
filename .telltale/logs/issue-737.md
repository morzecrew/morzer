# issue-737 · launchd's `status` runs a service's `tcp` and `http` checks

On branch `fix-launchd-status-checks-verify-selections` from `main` at
`795cf6d1`, executing [#737](https://github.com/morzecrew/morzer/issues/737),
its option 1: under launchd, `Status` runs the checks a service file declares,
which are `tcp` and `http` only, within the bound a status read's probes have.
RFC 0074 governs the runtime. Its row 77, `ASSUMED`, says `Status` reports a
declared check as unknown rather than running it, and this departs from it.
RFC 0073's row 26, `ASSUMED` and accepted, bounds a status's probes at 15
seconds together and reads one the bound cuts short as unknown, never healthy.
Option 2, the last result seen with its age, is not built. RFC 0074 decision
84 shares the branch; its options are in `.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md`, and nothing of it
is built until the author rules.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan, 2026-12-12

| File | Change | Rows |
|---|---|---|
| `internal/adapters/runtime/launchd/status.go` | `Status` runs each running service's checks once, together, through the adapter's `HealthWaiter`, bounded at 15 s: `healthy` when all pass, `unhealthy` when one fails, `unknown` when the bound or the caller ended them first. A service not running is not probed and keeps `unknown`. | 0074/77 (departed), 0073/26 |
| `internal/adapters/runtime/launchd/status_internal_test.go` | The assertion "a declared check is not run" becomes the check's result. Tests for a failing check, a check cut short and a stopped service. | |
| `pages/docs/reference/manifest.md` | The native `health` entry says `status` runs the checks. | |
| `CHANGELOG.md` | One `Changed` entry. | |

Unsettled, and how each is settled here:

1. **Row 77**, `ASSUMED`: departed, in the entry below.
2. **What a probe the bound cuts short reads**: `unknown`, as RFC 0073 row 26 has
   a status read's probes do. A failure seen once the bound has passed may be
   the bound's, so it is not reported as `unhealthy`. Not load-bearing: it
   follows an accepted row.
3. **Every caller of `Status` now waits on the probes.** That includes `apply`'s
   verify, `doctor`, `list` and `inspect`. A healthy local check answers in
   milliseconds and a hung one costs at most 15 s per read. Compose's `Status`
   costs a `docker compose ps` and no probe, since Docker runs the checks
   itself. This is the cost of option 1, which #737 asks for. Option 2 is
   what would remove it.

Two are load-bearing at most, under the gate's three.

```divergence
decision: 77
grade: ASSUMED
class: spec-gap
kind: departed
at: 2026-12-12T20:47:55Z
attempt: 1
claim: row 77 keeps a declared check unknown because a check runs from the program's working directory, which for a `release:` program is a copy `Status` must not write. But a service file takes only `tcp` and `http` checks, and neither reads a working directory, so the reason holds for no check a service declares. An operator then sees `running, unknown` where Compose shows `running, healthy`, and `doctor` cannot flag an unhealthy service. Built: `Status` runs each running service's checks once, together, bounded at 15 s as a status read's probes are. A service reads `healthy` when all pass and `unhealthy` when one fails. It reads `unknown` when the bound or the caller cut the probes short, when it is not running, or for any check type other than `tcp` or `http`. An unhealthy service now counts as not running wherever `ServiceState.Running` is asked, as an unhealthy container does under Compose
evidence: .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md:1045 — row 77; pages/docs/reference/manifest.md:393-395 — a service file's checks are `http` or `tcp`, a `command` check refused; internal/ports/health.go:40-48 — `WorkingDir` is for command checks; .telltale/specs/0073-an-interactive-operator-console/design.md:661 — row 26, probes bounded at 15 s together, cut short reads unknown; internal/lifecycle/ops/doctor.go:2253-2256 — doctor flags a running, unhealthy service
action: departed
proposal: ASSUMED — row 77's sentence on health becomes "`Status` runs a running service's `tcp` and `http` checks once, together, bounded at 15 seconds as a status read's probes are, and reads `healthy` or `unhealthy`; a probe cut short, a service not running, and any other check type read `unknown`, and a service declaring none reads `none` (#737)." Its sentences on the instance and the job's states stand.
```
