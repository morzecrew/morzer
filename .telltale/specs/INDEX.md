# RFCs

Design proposals for morzer. Each RFC captures a design before or while it is
built: the problem, the state of the code today, the locked decisions with
their rationale, and what is deliberately excluded.

## Live design work

Everything else in the table below has landed. Most of the directory has, which
is the point of this section: a reader looking for what is still being decided
should not have to pick those rows out of the whole design history.

Deliberately without a count. The sentence here used to carry one — "22 of 28",
pinned to 0.1.0 — and it was wrong by the next release, which is the argument
against putting a number anywhere it has to be maintained.

A list rather than a table, deliberately: the index table below is parsed, and a
second table of the same shape is a second set of rows for the same numbers.

**Being listed here is not the same as being scheduled.** Of the entries below,
only 0074's contract lane and authoring page, **0076–0078**, **0080**'s P2 and 0079's spikes have
work anybody can pick up: each is ruled, though not scheduled for a release.
0071 waits for a release ready to
declare its mark, and the rest of 0074 waits on RFC 0079,
Windows as a host.
0027 and 0031 have each shipped
a phase and gated the next one on a condition this project cannot manufacture —
a user who is not the author asking, an operator asking to keep images. Those are not
stalls, and 0027's own text says that if the condition never arrives, never
building P2 is the correct outcome. Each
bullet says which it is, because 🚧 in the table cannot: the status records that a
phase shipped, and a reader deciding what to work on needs the other half.

- **[0024 — The support bundle](0024-the-support-bundle/design.md).** ✅ Complete. The
  inventory, the archive, redaction proved against seeded values, `support
  redact --check`, an archive encrypted to the vendor and unreadable by the
  machine that wrote it, and now signed with 0028's key and readable back by
  `support inspect`. The window did close, so the declaration went through
  0018's `extensions` namespace — measured against a released binary, where a
  top-level field refuses the whole bundle. `inspect` will not verify against
  the key the archive names, which is 0026 §3.6's finding in a second artifact.
- **[0027 — Desired state in a repository](0027-desired-state-in-a-repository/design.md).**
  P1 shipped as `installation describe`. **P2 is gated on a user who is not the
  author asking for it**, and if that never happens the correct outcome is that
  P2 is never built.
- **[0031 — Images of pruned releases](0031-images-of-pruned-releases/design.md).**
  🚧 P1, the measurement on a real daemon, and P2, the build, have shipped:
  a pruned release's images leave the store unless a release of any
  installation still names them. What remains is gated on demand: an opt-out
  when an operator asks to keep them, and the Quadlet implementation with
  0023 P3.
- **[0071 — A release can start a new container beside the running one before stopping it](0071-a-release-can-start-a-new-container-beside-the-running-one-before-stopping-it/design.md).**
  📝 Proposed 2026-12-03 and ruled the same day, decisions 2, 4, 7, 12 and 18
  as leaned. Not scheduled: built once a release is ready to declare the
  mark.
- **[0074 — A native service runtime: launchd on macOS and SCM on Windows](0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md).**
  📝 Proposed 2026-12-04, with decisions 1–6 agreed by the author the same
  day on #529, and the rest ruled as leaned on 2026-12-05. P1 (#532)
  shipped in #572, P2 (#533) in #638 and P3 (#529) in #641. Windows
  waits for RFC 0079 (#534). Decision 84, which selections
  `release verify` reads, is open.
- **[0076 — A cryptographic policy per purpose, and the order post-quantum changes land in](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in/design.md),
  [0077 — Secret state and recovery keys on hybrid post-quantum age recipients](0077-secret-state-and-recovery-keys-on-hybrid-post-quantum-age-recipients/design.md)
  and [0078 — Post-quantum signatures beside minisign for releases, updates and attestations](0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/design.md).**
  📝 Proposed together 2026-12-05 and ruled the same day, every `OPEN` row as
  leaned. Not scheduled. 0076's P1, a read-only `doctor` report, shipped in
  #632, and its P2, the `crypto` section, in #655, with 0077's P3. The
  reader phases have shipped: 0077's P1 in #625, and 0078's P1 in #626.
  0078's P2, the manager's root, shipped in #648, and its P3's release half,
  the signers, in #683, #685 and #687, then its readers and authority in
  #689, #691 and #692, the machine's key in #698 and its statements in
  #708, which ends P3. 0077's P2, new keys, shipped in P1's release (#651),
  and its P3, the migration, after it (#654, #655, #669, #678 and #680).
- **[0079 — Windows as a host for an installation](0079-windows-as-a-host-for-an-installation/design.md).**
  📝 Proposed 2026-12-05 for #534, as RFC 0074's P4, and ruled the same day,
  every `OPEN` row as leaned. Not scheduled. Spikes S1–S5 on a Windows runner
  come first, and RFC 0074's P5 follows its P3.
- **[0080 — Values a release reads about its host and runtime, and files per platform](0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/design.md).**
  📝 Proposed 2026-12-05 for #528 and ruled the same day, decisions 1–7 as
  leaned. P1, the values, shipped in #620. P2, files per platform, needs
  nothing else and can start; it is not scheduled.

**An RFC retires from this section the moment it is ✅ Complete or ❌ Rejected**,
and its row in the index below carries it from then on. The file never moves and
is never deleted: 330 cross-references between RFCs use bare filenames, a
rejection that leaves no record gets re-proposed, and a shipped design is the
only account of why the code is shaped the way it is.

## Where execution disagreed

[`logs/`](../logs) records the places building something disagreed with the
design for it, classified by whether the design could have known. **One file per
unit of execution** — `.telltale/logs/wave-34.md`, `.telltale/logs/release-0.3.0.md` — rather than
one shared file, which is a write hotspot the moment two units run at once.
Every log is append-only: an entry that turns out to be wrong gets a later entry
saying so, never an edit.

The logs are deliberately not part of any RFC. An RFC edited to match what was
built is a document that has stopped recording that a decision ever changed, and
a separate file is the only way the change stays visible from both ends. So a
log's decision rows are proposals until an author accepts or refuses them, and
an accepted row cites the entry that produced it — `see .telltale/logs/wave-30.md
(D-024)`. That back-link is what makes the round trip auditable from both ends:
from the row to the evidence that forced it, and from the entry to whether
anything came of it.

**Waves 25 through 35 and the 0.3.0 release predate the current entry format**
and are reproduced in the prose they were written in, rather than retrofitted.
Each says so at its head.

## Allocating a number

The next free number is **0085**. Before creating an RFC, glance at the table
below (or `ls` this directory) and take the next unused integer — numbers
collide when minted in parallel. Update this table in the same change.

Filename: `NNNN-kebab-title.md`. Keep the `# RFC NNNN — Title` H1 and the
number in the filename in sync.

## Index

| # | Title | Status | One-line routing description |
|---|---|---|---|
| [0001](0001-update-and-rollback/design.md) | Update and rollback | ✅ Complete | Moving between releases: `update` and `rollback` as engine operations, with a rollback that refuses rather than guesses when the database cannot come back with the containers. |
| [0002](0002-rich-terminal-renderer/design.md) | Rich terminal renderer | ✅ Complete | What an operation looks like at a terminal: a live step list behind the rich mode, with plain output as the reference it may not diverge from. |
| [0003](0003-secrets-recovery-and-onboarding/design.md) | Secrets, recovery and onboarding | ✅ Complete | Making the offline recovery key usable — exporting an installation's identity, importing it onto a rebuilt machine, and editing secrets without leaving plaintext behind. |
| [0004](0004-distribution-and-verification/design.md) | Distribution and verification | ✅ Complete | How a release bundle reaches a machine and what is checked when it arrives: several transports behind one registry, signature verification, and an offline path. |
| [0005](0005-continuous-integration-and-release/design.md) | Continuous integration and release automation | ✅ Complete | The build pipeline: what runs on a change, what runs on a tag, and how CI and a developer's machine are kept from drifting apart. |
| [0006](0006-documentation-site/design.md) | Documentation site | ✅ Complete | Where the documentation lives and how it is kept true: a versioned site split by audience, with a build that fails on drift from the code it describes. |
| [0007](0007-operator-parameters/design.md) | Operator parameters | ✅ Complete | The knobs an operator may set after install — declared by the release, typed and validated, and delivered to Compose, templates and hooks under one name. |
| [0008](0008-test-coverage-program/design.md) | Testing the claims: a coverage programme to 95% | ✅ Complete | A deliberate programme to raise test coverage, and to make every advertised security property name the test that enforces it rather than the paragraph that claims it. |
| [0009](0009-backup-targets/design.md) | Backup targets: getting a backup off the machine | ✅ Complete | Getting a backup off the machine that took it: a target port with several schemes, and the credential problem that restoring from one creates. |
| [0010](0010-compose-volume-capture/design.md) | Capturing Compose volumes | ✅ Complete | Backing up a project's named volumes, and the consistency question that decides whether a copy of a running volume is a backup at all. |
| [0011](0011-bundled-container-images/design.md) | Bundled container images | ✅ Complete | Installing a release on a machine that cannot reach the vendor's registry, by letting the bundle carry its own container images. |
| [0012](0012-packing-images-into-a-bundle/design.md) | Packing images into a bundle | ✅ Complete | The vendor's side of a bundle that carries images: a command that copies them out of the registry into the bundle and re-signs the tree. |
| [0013](0013-bundle-authoring-experience/design.md) | Bundle authoring experience | ✅ Complete | What a bundle vendor meets: a `verify` that catches what it currently passes, and a scaffold whose output verifies unedited. |
| [0014](0014-building-a-release-bundle/design.md) | Building a release bundle | ✅ Complete | The two steps between a bundle source tree and something publishable, and why signing has to sit between them. |
| [0015](0015-notifications/design.md) | Notifications | ✅ Complete | Telling somebody an operation finished, for the operations that run with nobody watching. |
| [0016](0016-update-checking-and-unattended-updates/design.md) | Update checking and unattended updates | ✅ Complete | Learning that a newer release exists, and the gate that decides which ones may be installed without a human. |
| [0017](0017-recovery-artifacts/design.md) | Recovery artifacts | ✅ Complete | How many artifacts it takes to rebuild a lost machine, and making the one every operator already has carry the identity. |
| [0018](0018-the-pre-1-0-manifest-surface/design.md) | The pre-1.0 manifest surface | ✅ Complete | A one-time sweep of the manifest before the first tag freezes it, since strict decoding makes every field at every level permanent. |
| [0019](0019-the-command-surface/design.md) | The command surface | ✅ Complete | The surface an operator meets before any capability: how `--help` is organised, how output is rendered, and where the command reference is found. |
| [0020](0020-several-installations-on-one-machine/design.md) | Several installations on one machine | ✅ Complete | One machine holding more than one installation: saying which are there, and refusing to guess which one a command was meant for. |
| [0021](0021-into-the-running-deployment/design.md) | Into the running deployment | ✅ Complete | The commands for when the deployment is running and something is wrong — logs, process state, resource use, and a command inside a container. |
| [0022](0022-bootstrapping-the-manager/design.md) | Bootstrapping the manager | ✅ Complete | Getting the manager onto a machine in the first place: an install script that verifies what it downloaded, and instructions somebody has run. |
| [0023](0023-runtimes-beyond-compose/design.md) | Runtimes beyond Compose | ✅ Complete | Grading the runtime port by writing a second implementation of it — rootless Podman with Quadlet — on the theory that a port with one adapter is a guess rather than an abstraction. |
| [0024](0024-the-support-bundle/design.md) | The support bundle | ✅ Complete | One redacted archive an operator can hand to a stranger, because every command a vendor has runs before the bundle leaves their machine and none after. |
| [0025](0025-attesting-an-installation/design.md) | Attesting an installation | ✅ Complete | Making the manager's evidence leave the machine as a signed statement, and binding the feature to a verifier that can fail for a reason other than corruption. |
| [0026](0026-fleet-as-a-read-model/design.md) | Fleet as a read model | ✅ Complete | Seeing many machines without a control plane: each publishes one signed row to a bucket, the reader can never act, and a roster names who is expected and which key each signs with. |
| [0027](0027-desired-state-in-a-repository/design.md) | Desired state in a repository | 🚧 In progress | One file that fully determines an installation, written to be read rather than applied — and the boundary written down so applying it stays gated. |
| [0028](0028-the-machines-signing-identity/design.md) | The machine's signing identity | ✅ Complete | The key three other RFCs assumed a machine already had: what may sign for itself, why that does not reopen the rule keeping release keys off hosts, and what a rebuild does to a chain. |
| [0029](0029-macos-as-a-development-host/design.md) | macOS as a development host | ✅ Complete | Making `GOOS=darwin` compile, and then bounding what that means: a tier for authoring and evaluating bundles on a Mac, never for running a production installation. |
| [0030](0030-unit-enablement-is-the-operators/design.md) | Unit enablement is the operator's | ✅ Complete | Where the manager's authority over its own units ends: `systemctl disable` sticks until `init --repair`, an installation can declare no backup timer, and the units stay in `/etc/systemd/system`. |
| [0031](0031-images-of-pruned-releases/design.md) | Images of pruned releases | 🚧 In progress | Removing the images a pruned release leaves in the runtime's store, without touching any that a release of another installation on the same machine still names. |
| [0032](0032-secrets-a-non-root-container-can-read/design.md) | Secrets a non-root container can read | ✅ Complete | Letting a bundle name the numeric owner of a rendered secret file, so a container that does not run as root can read the Compose file secret the manager renders for it. |
| [0033](0033-the-schema-a-migration-service-leaves/design.md) | The schema a migration service leaves | ✅ Complete | Where the schema recorded after a converge comes from when its migrations run in a one-shot container, which has no descriptor to report on |
| [0034](0034-removing-an-installation/design.md) | Removing an installation | ✅ Complete | Taking one installation off a machine with `installation remove`: what goes, what stays with the data by default, how it is confirmed, and the record it leaves. |
| [0035](0035-tasks-an-operator-runs-on-demand/design.md) | Tasks an operator runs on demand | ✅ Complete | Letting a release declare named commands an operator runs on a deployed machine, as a one-shot container of a release service, under the lock and refused on machines the vendor ruled out. |
| [0036](0036-generating-a-secret-a-new-release-declares/design.md) | Generating a secret a new release declares | ✅ Complete | What `update` does with a secret the release it installs adds: which it generates, where, how it is turned off, and why `apply` and `rollback` do not. |
| [0037](0037-freshness-of-a-signed-release/design.md) | Freshness of a signed release | ✅ Complete | Stopping a correctly signed but stale release from being installed, or from being the newest a machine ever learns of: rollback to an older release, and a frozen channel. |
| [0038](0038-credentials-for-https-bundle-sources/design.md) | Credentials for HTTPS bundle sources | ✅ Complete | Fetching a bundle from an HTTPS server that requires a login, without the credential reaching argv, the journal or another host. |
| [0039](0039-publishing-a-bundle-to-an-oci-registry/design.md) | Publishing a bundle to an OCI registry | ✅ Complete | Publishing a bundle archive to an OCI registry with morzer's own command: an existence check, morzer's media types, channel tags moved after the push, and both digests reported. |
| [0040](0040-keeping-an-installation-down/design.md) | Keeping an installation down | ✅ Complete | Taking a product down on purpose and keeping it down across a reboot and an unattended update, until an operator starts it again. |
| [0041](0041-files-an-operator-passes-to-a-task/design.md) | Files an operator passes to a task | ✅ Complete | Passing a local file to a release's task: declared inputs, staged per operation and mounted read-only into the one-off container. |
| [0042](0042-settings-an-operator-changes-after-init/design.md) | Settings an operator changes after init | ✅ Complete | Changing what `init` fixed on a running installation, which only a repair or a hand-edited state file could: the signature requirement, the domains, the retention counts and the profile. |
| [0043](0043-notifications-that-survive-a-failed-delivery-and-a-scheduled-doctor/design.md) | Notifications that survive a failed delivery, and a scheduled doctor | ✅ Complete | Keeping a notification its target did not accept, marking redeliveries, and a timer that runs `doctor` and notifies what it finds on a machine nobody watches. |
| [0044](0044-configuration-drift-an-operator-can-see/design.md) | Configuration drift an operator can see | ✅ Complete | Showing on the machine which configuration files differ from what the installed release renders, and warning in `doctor` before an `apply` replaces a hand edit. |
| [0045](0045-preflight-checks-a-vendor-ships/design.md) | Preflight checks a vendor ships | ✅ Complete | Checks a bundle ships as executables, run with the manager's own preflight checks and in `doctor`, through the hook ABI's reserved `preflight` phase. |
| [0046](0046-updating-the-manager-itself/design.md) | Updating the manager itself | ✅ Complete | Telling an operator that the manager binary is out of date, and whether `morzer self-update`, which RFC 0022 refused, should replace it in place. |
| [0047](0047-exporting-status-and-doctor-to-prometheus/design.md) | Exporting status and doctor to Prometheus | ✅ Complete | Exporting what `status` and `doctor` know as Prometheus metrics, through the node exporter's textfile directory, so a monitored machine can alert on an installation. |
| [0048](0048-a-configuration-target-that-lands-on-an-existing-file/design.md) | A configuration target that lands on an existing file | ✅ Complete | What `update` does with a file already at a path the new release renders for the first time: show it in the plan, keep a copy or refuse, and hold an unattended update. |
| [0049](0049-pruning-the-attestations-a-machine-keeps/design.md) | Pruning the attestations a machine keeps | ✅ Complete | Bounding the signed statements under the attestation directory, which nothing prunes: what the limit counts, which statements are never removed, and whether the targets' copies go too. |
| [0050](0050-restarting-a-service-and-an-interactive-exec/design.md) | Restarting a service, and an interactive exec | ✅ Complete | Two commands RFC 0021 left out: `restart` for one service, and an `exec` with stdin and a TTY, with what each does to the deployment, the journal and the runtime port. |
| [0051](0051-resuming-an-interrupted-restore/design.md) | Resuming an interrupted restore | ✅ Complete | Continuing a restore that was interrupted or cleared from its first unfinished step, without restoring again what already went back, and when a release's restore hook may run twice. |
| [0052](0052-trusting-a-releases-key-on-first-use/design.md) | Trusting a release's key on first use | ✅ Complete | How an installation comes to trust a vendor's signing key without the operator typing it: a key the first release ships, and a trusted key meaning a required signature. |
| [0053](0053-several-profiles-per-installation/design.md) | Several profiles per installation | ✅ Complete | Letting an installation run several deployment profiles at once, so a bundle's independent overlays need no combined profile: which profiles may combine, in what order, and what templates see. |
| [0054](0054-multi-line-text-parameters/design.md) | Multi-line text parameters | ✅ Complete | A parameter type for multi-line values that are not secret, such as routing rules or allow lists: what it accepts, how an operator sets and edits one, and how templates, Compose and hooks receive it. |
| [0055](0055-macos-as-a-host-for-an-installation/design.md) | macOS as a host for an installation | ✅ Complete | Making macOS a supported host for an installation that runs unattended, opted into per release, in place of RFC 0029's development-only tier. |
| [0056](0056-one-change-to-settings-parameters-and-secrets/design.md) | One change to settings, parameters and secrets | ✅ Complete | One operation that changes installation settings, parameters and secrets together from a document on stdin: recorded, rendered, converged and health-checked once, and undone whole on failure. |
| [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself/design.md) | Desired state an installation pulls and applies to itself | ✅ Complete | An installation pulling a signed, encrypted change addressed to it from a target, and applying it to itself as one operation, so one authority can manage many machines without anything listening. |
| [0058](0058-values-a-document-gives-the-release-an-installation-updates-to/design.md) | Values a document gives the release an installation updates to | ✅ Complete | A desired-state document giving values for names the staged release manages and the installed one does not, kept pending until the update to that release takes them. |
| [0059](0059-ports-a-release-needs-by-address-protocol-and-profile/design.md) | Ports a release needs, by address, protocol and profile | ✅ Complete | A `requirements.ports` entry naming its address, protocol and profile, so preflight and `machine.ports` check what a release really publishes. |
| [0060](0060-a-mac-loads-a-bundle-s-images-through-a-relay/design.md) | A Mac loads a bundle's images through a relay | ✅ Complete | Loading a bundle's own images on a Mac, where Docker Desktop's daemon cannot reach the manager's loopback, by relaying its pull through a container. |
| [0061](0061-backup-state-a-fleet-can-see/design.md) | Backup state a fleet can see | ✅ Complete | Letting an authority reading fleet rows, and `doctor` on the machine, tell when an installation's backups would be lost with it: none left the machine, they stopped, or no recovery key. |
| [0062](0062-backups-of-each-installation-under-a-prefix-of-its-own/design.md) | Backups of each installation under a prefix of its own | ✅ Complete | Keeping each installation's backups on a shared target under a prefix of its own, so ids cannot collide, each machine reads only its own, and a credential can be limited to one installation. |
| [0063](0063-a-release-that-keeps-no-data/design.md) | A release that keeps no data | ✅ Complete | Letting a release say its product keeps no data, so its backups hold the configuration and the export alone, and an update, attended or not, needs no `--force`. |
| [0064](0064-a-secret-delivered-as-an-environment-variable/design.md) | A secret delivered as an environment variable | ✅ Complete | Letting a secret reach a service as an environment variable, through an env file morzer renders per service, for stock images that read a password from the environment alone. |
| [0065](0065-values-a-template-derives-from-the-installation/design.md) | Values a template derives from the installation | ✅ Complete | Template functions seeded by the installation's id, so a fleet's intervals, cron fields and picks differ between machines and stay put on each. |
| [0066](0066-reaching-a-backup-target-through-a-proxy/design.md) | Reaching a backup target through a proxy | ✅ Complete | Letting a backup target and `sync.target` name a proxy every request to them goes through, so an object store never sees a machine's address, and never falls back to a direct connection. |
| [0067](0067-env-secret-delivery-checked-against-the-runtime/design.md) | Env-secret delivery checked against the runtime | ✅ Complete | Checking, before a service starts, that each variable an `env` secret delivers resolves in the runtime's own configuration to the secret, compared by fingerprint. |
| [0068](0068-a-desired-state-document-names-the-release-a-machine-installs/design.md) | A desired-state document names the release a machine installs | ✅ Complete | Letting an authority's document name the release a machine installs from its own channel, or hold it, on machines that allow it, so a fleet can update in waves without a login per machine. |
| [0069](0069-a-git-repository-a-machine-syncs-and-publishes-through/design.md) | A git repository a machine syncs and publishes through | ✅ Complete | Letting a machine fetch its desired-state documents from, and publish its fleet row and facts to, a private git repository, one ref per writer, for a fast sync loop without per-request costs. |
| [0070](0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/design.md) | A desired-state document sets how often a machine syncs and reports, within bounds the machine sets | ✅ Complete | Let an authority's document set how often a machine fetches, reads its hint and publishes its row, held within bounds the machine's operator sets. |
| [0071](0071-a-release-can-start-a-new-container-beside-the-running-one-before-stopping-it/design.md) | A release can start a new container beside the running one before stopping it | 📝 Draft | Starting a marked service's new container beside the running one and stopping the old only once the new is healthy, so an update leaves no gap behind a proxy that stays up. |
| [0072](0072-a-proxy-reached-over-tls-so-its-login-never-crosses-in-the-clear/design.md) | A proxy reached over TLS, so its login never crosses in the clear | ✅ Complete | An `https://` proxy scheme: TLS to the proxy itself, with the CONNECT and its login inside, before TLS to the target, so a proxy's login and the target it names never cross the network readable. |
| [0073](0073-an-interactive-operator-console/design.md) | An interactive operator console | ✅ Complete | A `morzer tui` that observes a machine's installations, their status, releases, backups and history, through the reports the CLI already draws, with any action handed to a command ruled separately. |
| [0074](0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md) | A native service runtime: launchd on macOS and SCM on Windows | 📝 Draft | Running a release's services natively under the host's service manager, launchd on macOS and SCM on Windows, from verified native payloads in an image index, over one shared runtime layer. |
| [0075](0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/design.md) | Boot steps a release declares, run at a named stage of host boot | ✅ Complete | Letting a release run a command of its own at a named stage of a Linux host's boot, before the network or before its services, through units morzer writes from the applied release and removes with it. |
| [0076](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in/design.md) | A cryptographic policy per purpose, and the order post-quantum changes land in | 📝 Draft | What the post-quantum migrations share: a cryptographic mode and floor per purpose and owner instead of one switch, and the release order that puts every reader before its writer. |
| [0077](0077-secret-state-and-recovery-keys-on-hybrid-post-quantum-age-recipients/design.md) | Secret state and recovery keys on hybrid post-quantum age recipients | 📝 Draft | Moving secret state, backups and recovery keys to hybrid post-quantum age recipients, one whole recipient set at a time, without stranding the offline recovery key. |
| [0078](0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/design.md) | Post-quantum signatures beside minisign for releases, updates and attestations | 📝 Draft | Adding ML-DSA signatures beside minisign on releases, self-update, the channel index and machine statements, with a post-quantum manager root bootstrapped before it is required. |
| [0079](0079-windows-as-a-host-for-an-installation/design.md) | Windows as a host for an installation | 📝 Draft | Making Windows a host morzer builds for and runs on as an elevated manager, with POSIX primitives replaced, secrets under BitLocker and Task Scheduler as supervisor, for RFC 0074's SCM runtime. |
| [0080](0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/design.md) | Values a release reads about its host and runtime, and files per platform | 📝 Draft | Letting a release read its host's platform and architecture in templates, Compose files and hooks, and its runtime in templates and hooks, and leave a file out on a platform. |
| [0081](0081-backup-components-compressed-before-they-are-encrypted/design.md) | Backup components compressed before they are encrypted | ✅ Complete | Compressing each backup component before it is encrypted, so a backup costs what its contents compress to, and what a restore bounds when it inflates a component somebody else wrote. |
| [0082](0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets/design.md) | Pruning the attestations a machine pushes to its backup targets | ✅ Complete | Bounding the statements a machine pushes to its backup targets: a prefix per installation so it can tell and delete its own, a count it sets, and which side decides what is missing. |
| [0083](0083-a-redesigned-console-that-bare-morzer-opens/design.md) | A redesigned console that bare morzer opens | 📝 Draft | Make the operator console the front door: bare `morzer` opens it on a terminal, rebuilt on Bubble Tea v2 with working focus and scrolling, an actions palette and a first-run setup through `init`. |
| [0084](0084-one-release-for-several-platforms-runtimes-narrowed-to-platforms-and-data-per-runtime/design.md) | One release for several platforms: runtimes narrowed to platforms, and data per runtime | 📝 Draft | Ship one release for Linux and a Mac: a runtime narrowed to the platforms it runs on, `init` choosing by the host's platform, and `backup.data` declared per runtime. |

## Status legend

- 📝 **Draft** — proposed, not started
- 🚧 **In progress** — partially shipped
- ✅ **Complete** — fully shipped
- ❌ **Rejected / withdrawn**
