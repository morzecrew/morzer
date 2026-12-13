# rfc-0072-https-proxy · An https:// proxy scheme

Executed RFC 0072 (.telltale/specs/0072-a-proxy-reached-over-tls-so-its-login-never-crosses-in-the-clear/design.md) against branch `rfc-0072-build`, from the plan at the session's scratchpad `rfc-0072-plan.md`.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text. The
rows proposed below are put forward for the author to accept or refuse;
execution does not write them into a decision table itself.

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T18:24:00Z
attempt: 1
claim: dialThrough sent every scheme but http to SOCKS5, so https would have been dialled as SOCKS; the RFC's sketch shows an https case without saying the SOCKS branch must stop matching it
evidence: internal/adapters/proxydial/proxydial.go:107
action: decided
proposal: ASSUMED — dialThrough dials SOCKS5 only for socks5 and socks5h; http and https both send CONNECT, https after TLS to the proxy.
```

The old branch read `u.Scheme != "http"`. Leaving it would have handed an
https route to the SOCKS dialer, which fails, so the next proxy would be
tried and nothing would leak. But the scheme would never work.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T18:24:30Z
attempt: 1
claim: §6 asks for proxylab's HTTPS kind with httptest's certificate without saying how a raw listener gets it; httptest exports no certificate for that
evidence: test/proxylab/proxylab.go:81
action: decided
proposal: ASSUMED — proxylab's HTTPS kind takes the certificate from an unstarted httptest server's TLS configuration, so a test trusting any httptest server trusts the proxy, and its URL with a name the certificate lacks (localhost) is the unverifiable proxy.
```
