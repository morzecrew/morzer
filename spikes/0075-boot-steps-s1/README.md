# Spike S1: boot steps on real systemd hosts

This answers spike S1 in [RFC 0075](../../.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/design.md)
§10 and §12, raised in #545. The deliverable is two things:

- the findings below;
- the log [`.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md`](../../.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md), which holds one
  entry per decision row the findings bear on, each with a proposal.

This directory is what produced them. It is kept so the numbers can be re-run
rather than believed. Nothing in morzer is built or changed. The units here are
rendered by a shell function that follows §5.2 as written.

## Why real machines

The questions are about a boot: the initrd, the first packet that leaves, and
what happens at shutdown.

[`environmentfile-at-boot`](../environmentfile-at-boot/) uses a container with
systemd as PID 1. That container has no initrd and no NIC of its own, and a
host shutdown never happens inside it. So S1 uses two QEMU/KVM guests built
from each distribution's stock cloud image:

- one host whose network is brought up by systemd-networkd;
- one host whose network is brought up by NetworkManager.

The whole spike needs no root:

- the network is QEMU's user mode;
- cloud-init is seeded with NoCloud over HTTP, passed through `-smbios`;
- the harness reaches each guest through a port forwarded to loopback.

| | networkd host | NetworkManager host |
|---|---|---|
| Image | Ubuntu 26.04 server cloud image | Fedora Cloud Base Generic 45-1.4 |
| OS | Ubuntu 26.04.1 LTS | Fedora Linux 45 (Cloud Edition) |
| systemd | 259 (259.9-0ubuntu0.1) | 262 (262-3.fc45) |
| Kernel | 7.0.0-44-generic | 7.2.11-300.fc45 |
| Network | systemd-networkd, through netplan.io 1.2 | NetworkManager 1.58.1 |
| initramfs | dracut 110-11ubuntu0.1 | dracut 111-4.fc45 |
| Engine | docker.io 29.1.3, from the archive | moby-engine 29.10.1, from the archive |
| cloud-init | 26.2 | 26.2 |

The VM host ran QEMU 11.1.3 with KVM. Each guest had 2 vCPUs and 2 GiB of RAM,
used a q35 machine type and a virtio-net NIC, and booted with `-no-reboot`, so
every boot is one QEMU process. [`results/hosts.txt`](results/hosts.txt)
records the package versions as the guests reported them, along with each
distribution's own `nftables.service`.

## How it measures

Each boot is measured in three ways, so that the order is shown more than once.

1. **The guest's own clock.** `guest.sh collect` reads monotonic timestamps from
   `systemctl show`:
   - the step's `ExecMainExitTimestampMonotonic`;
   - when `network-pre.target` was reached;
   - when the network manager left `inactive`;
   - when docker, the boot job and `network-online.target` came up.

   These are all one clock, the kernel's.
2. **A host clock, from outside the guest.** [`harness.py`](harness.py) starts
   QEMU and timestamps two streams on its own monotonic clock:
   - every line on the guest's serial console, which includes systemd's
     `Finished`/`Failed` status lines;
   - every frame on the guest's NIC, mirrored by `filter-mirror`.

   So "the step ended" and "the first frame left" are compared without any
   guest clock involved.
3. **A packet capture, from outside the guest.** QEMU's `filter-dump` writes the
   same netdev to a pcap. Its timestamps come from QEMU's virtual clock plus the
   start time in whole seconds, so they cannot be lined up with the serial
   console. The pcap is used for three checks: its count of guest frames, its
   first frame, and how late the harness read each mirrored frame. QEMU stamps
   the dump as the frame passes, so the mirror's time minus the dump's, less
   its smallest value in the boot, is the read's delay. In all 50 boots the
   count and the first frame match the mirror. The delay was at most 3.3 ms
   from the real root to 1 s after the network manager started, and 2.6 ms
   from the shutdown on; the worst anywhere was 43 ms. The serial console has
   no second record to check its reads against. The pcaps are not
   committed; [`report.py`](report.py) prints a one-line summary of each.

The step's command, [`guest/boot-probe`](guest/boot-probe), prints a line when
it starts and when it ends. Each line shows every interface's operstate, its
kernel flags (bit `0x1` is `IFF_UP`), its `tx_packets` counter, and the number
of default routes. The line goes to the journal and to the serial console in a
single write. So "it finished with `tx=0`, the link down and no route" is a
statement the guest makes about itself.

**The assertion the design would be wrong without** is that the network stack
*waits* for the step. If a fast step merely happens to finish before
networkd/NM starts, the order is luck. The `slow` scenario tests this: the step
sleeps for 15 s.

- The network manager starts 2–5 ms after the step's `Finished` line.
- The first frame leaves 75–110 ms after that.
- Both arrive 15 s later than in the boots with a fast step.

The control is the `nowants-nocloud` scenario: the same slow step without
`Wants=network-pre.target`, with everything else that wants the target turned
off. In that boot nothing waits, and the probe reports frames already sent
before it finishes.

## Running it

**Images.** Download each one from its distribution's own site, check the
signature, and keep each in a directory of its own, away from the scripts:

```sh
mkdir img-ubuntu && cd img-ubuntu
u=https://cloud-images.ubuntu.com/releases/26.04/release
curl -fLO $u/ubuntu-26.04-server-cloudimg-amd64.img -fLO $u/SHA256SUMS -fLO $u/SHA256SUMS.gpg
curl -fsS 'https://keyserver.ubuntu.com/pks/lookup?op=get&search=0xD2EB44626FDDC30B513D5BB71A5D6C4C7DB87C81' >uec.asc
gpg --import uec.asc && gpg --verify SHA256SUMS.gpg SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
cd .. && mkdir img-fedora && cd img-fedora
f=https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/x86_64/images
curl -fLO $f/Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2 -fLO $f/Fedora-Cloud-45-1.4-x86_64-CHECKSUM
curl -fsSO https://fedoraproject.org/fedora.gpg
gpg --import fedora.gpg && gpg --verify Fedora-Cloud-45-1.4-x86_64-CHECKSUM
sha256sum -c --ignore-missing Fedora-Cloud-45-1.4-x86_64-CHECKSUM
```

**Runs.** [`run.sh`](run.sh) works through a plan of scenarios, one boot each.

Every run begins with a preparation boot. The first one provisions the guest,
which installs the engine and nftables. Each preparation boot copies
[`guest/`](guest/) into the guest, runs the setups, and renders the first
scenario. After that, every boot renders the next scenario before it reboots.

The commands below are the three runs as they were made. `W` is a directory
outside the repository.

```sh
# run 1: both hosts as shipped
./run.sh ubuntu "$IMG_UBUNTU" "$W/ubuntu"
./run.sh fedora "$IMG_FEDORA" "$W/fedora"
# run 2
PHASE=p2 PLAN="@initrd-net-off shape:3 slow:1 killswitch:1 shutdown:2 stopped:1 slowundo:1 ignoreterm:1 @no-ufw nowants-nocloud:1 wants-nocloud:1" \
  ./run.sh ubuntu "$IMG_UBUNTU" "$W/ubuntu"
PHASE=p2 PLAN="shape:1 shutdown:2 killswitch:1 stopped:1 slowundo:1 ignoreterm:1 @no-netgen nowants-nocloud:1 wants-nocloud:1 @initrd-net-on initrd:1" \
  ./run.sh fedora "$IMG_FEDORA" "$W/fedora"
# run 3: the two scenarios run 2 could not measure (see caveats)
PHASE=p3 LIVE=0 PLAN="slowundo:1 ignoreterm:1" ./run.sh ubuntu "$IMG_UBUNTU" "$W/ubuntu"
PHASE=p3 LIVE=0 PLAN="@initrd-net-reset slowundo:1 ignoreterm:1" ./run.sh fedora "$IMG_FEDORA" "$W/fedora"
# the reports
python3 -I report.py "$W/ubuntu" boot- >results/ubuntu-run1.txt   # p2-boot-, p3-boot- for runs 2 and 3
```

The first measured boot of runs 1 and 2 also runs two checks in the guest:
[`guest/envfile.py`](guest/envfile.py) and `guest.sh live`.

`results/hosts.txt` also includes the output of `sudo sh guest.sh
initrd-facts`. That came from one extra boot of the Ubuntu guest after run 3.

| Scenario | What `guest.sh scenario` renders |
|---|---|
| `shape` | a `before-network` step rendered as §5.2; a `before-services` step, `prep`, which asks the real engine for its version; and the boot job's stand-in, with `serviceTemplate`'s ordering |
| `slow` | the `before-network` step sleeping 15 s, with `TimeoutStartSec=30` |
| `chain` | three `before-network` steps in list order, each `After=` the previous one: `c1` exits 1; `c2` sleeps past a 5 s timeout; `c3` exits 2 and writes to fd 3 |
| `shutdown` | `shape`, with `Conflicts=shutdown.target` added to the `before-network` step and `shutdown.target` added to its `Before=`, as Debian's `nftables.service` has them |
| `killswitch` | the step loads an nft output-drop table with counters, which lets only loopback and TCP to the QEMU host through |
| `stopped` | the step with decision 12's marker present |
| `nowants-nocloud`, `wants-nocloud` | the slow step without and with `Wants=network-pre.target`, with cloud-init disabled and, from the setups, `ufw` (Ubuntu) or `systemd-network-generator` (Fedora) disabled as well |
| `slowundo` | a step that exits 1, with an undo that takes 20 s |
| `ignoreterm` | a step that ignores SIGTERM and sleeps past a 5 s timeout |
| `initrd` | the plain step, on Fedora with NetworkManager in the initrd (`dracut-network`, `rd.neednet=1 ip=dhcp`) |

Every step renders `ExecStopPost=<release>/hooks/boot-probe undo`, the undo
decision 13 leans to. The undo prints `$SERVICE_RESULT`, `$EXIT_CODE` and
`$EXIT_STATUS`, the state of both network managers, and the IPv4 addresses
still present.

## What it showed

### 1. Does a `before-network` step finish before the first packet leaves?

The answer is yes on both hosts, with the network manager waiting for the step.
The exception is an interface that the initrd has already brought up, and
Ubuntu 26.04's stock cloud image does exactly that.

| Host, configuration | Boots | Frames out before the step ended | The probe at the step's end | Network manager starts after the step | First frame after the manager starts |
|---|---|---|---|---|---|
| Fedora 45, as shipped | 21 | 0 in every boot | link down, `tx=0`, no route | 0.58–1.16 s after a fast step; 2–3 ms when the step is the last thing it waits for | 0.08–0.16 s (one boot: 0.54 s) |
| Ubuntu 26.04, initrd networking off | 12 | 0 in every boot | link down, `tx=0`, no route | 0.13–0.25 s after a fast step; 3–5 ms when the step is the last | 0.07–0.10 s |
| Ubuntu 26.04, as shipped | 12 | 7 (fast step) to 16 (slow step); 5–7 of them before the real root's systemd started | **link up, `tx=7`, a default route, already at the step's start** | 0.14–0.33 s after a fast step; 3–24 ms when the step is the last | (the interface never went down) |
| Fedora 45, NetworkManager in the initrd | 1 | 17, 12 of them before the real root's systemd started | link up, `tx=17`, a route | 0.95 s | (the interface never went down) |

Sources: [`results/*-run1.txt`](results/), [`-run2`](results/), and
[`-run3`](results/), one block per boot.

- **The slow step, on Fedora.** The step exited at 20.396 s and
  `network-pre.target` was reached at 20.399. NetworkManager started at 20.401
  (guest clock). On the host clock, the `Finished` line came at 22.084 s,
  NetworkManager at 22.086, and the first frame at 22.173. See
  `results/fedora-run1.txt:236-256`.
- **The slow step, on Ubuntu** with initrd networking off, gave 20.207, 20.210
  and 20.288 s, at `results/ubuntu-run2.txt:149`.
- **Ubuntu's stock initrd configures the NIC.**
  - Ubuntu 26.04 builds its initramfs with dracut. The stock configuration
    includes the modules `dyn-netconf` and `systemd-networkd`, plus
    `dracut-default.network`, which sets `DHCP=yes` on every link that is not
    loopback.
  - The initrd's networkd takes a DHCPv4 lease about 1.6 s into the boot, and
    the address survives the switch root.
  - Ubuntu ships an opt-out in `dracut-core`, which is not linked by default:
    `ln -s /usr/lib/dracut/dracut.conf.d/no-network/10-no-network.conf
    /etc/dracut.conf.d/` followed by `dracut -f`. Run 2 uses it.

  See `results/hosts.txt` and `results/ubuntu-run1.txt:3-23`.
- **Wants= is load-bearing.**
  - On both stock images something else already wants `network-pre.target`:
    `ufw` and `cloud-init-local` on Ubuntu, and `systemd-network-generator` and
    `cloud-init-local` on Fedora. That is why the `nowants-nocloud` control
    turns those off.
  - In the control, without the step's `Wants=`, the target was never reached
    and the manager started while the step slept. The step finished with the
    link up and 83 frames sent on Fedora (`results/fedora-run2.txt:297`), and
    154 on Ubuntu (`results/ubuntu-run2.txt:405`). The mirror outside the guest
    counted the same 83 and 154 frames out before the step's last line, so the
    host's count and the guest's own counter agree.
  - With `Wants=` back, everything waited (`wants-nocloud`, the next block in
    each file).
  - Ubuntu's control left `cloud-init-local` in the target's `WantedBy=`, but
    the target was still never reached: the unit is loaded, and evidently not
    part of the boot transaction once cloud-init is disabled.
- **The kill switch.** An nft `output` chain with policy drop did not stop DHCP
  or ARP on either host. The capture saw a DHCP discover and request (Ubuntu)
  and a DHCP request (Fedora) leave, while the chain's `udp dport 67` counter
  read 0. DHCP clients and ARP send through packet sockets, which bypass the
  inet hooks. Everything else was dropped: DNS, ICMPv6, and the kernel's
  MLD/ND. See [`results/killswitch.txt`](results/killswitch.txt). This is a
  property of nft's output hook, not of the harness. An `egress` hook on a
  `netdev` table would see these frames; that was not tested.

### 2. Does a `before-services` step run between the engine and the boot job?

The answer is yes, on both hosts, with the **real Docker** from each
distribution's archive. The boot job is a stand-in that runs the probe, since
morzer is not installed in the guests.

In every `shape` and `shutdown` boot, `prep` ran after `docker.service` and
`network-online.target` were active and asked the engine for its version
(`docker=29.1.3`, `docker=29.10.1`). The stand-in started only after `prep`
had finished. For example, in `results/ubuntu-run1.txt:15-32`:

- `network-online.target` at 25.172 s;
- docker at 26.314 s;
- `prep` exited at 26.477 s;
- `s1demo.service` at 26.514 s.

### 3. What does `ExecStopPost=` do?

| When | What ran | `SERVICE_RESULT` / `EXIT_CODE` / `EXIT_STATUS` | Against the network |
|---|---|---|---|
| Reboot or poweroff, `before-network` step rendered as §5.2 | **nothing**: no undo in any shutdown of runs 2 and 3 | n/a | n/a |
| Reboot, the same step with `Conflicts=` and `Before=shutdown.target` | the undo | `success` / `exited` / `0` | **after** the network manager stopped and after `network-pre.target` stopped. On Ubuntu, networkd had already sent a DHCP release and removed the address. On Fedora, NetworkManager left the address and route in place, and in 1 of 2 shutdowns a frame (a kernel MLD report) left after the undo |
| Reboot, `before-services` step (default dependencies) | the undo, at every shutdown where its environment file still existed | `success` / `exited` / `0` | before: after the boot job stopped, while the engine and the network were still up |
| Failed start (exit 1) | the undo, at once | `exit-code` / `exited` / `1` | before: the network waits for it |
| Start timed out | the undo, at once | `timeout` / `killed` / `TERM` | before |
| Start timed out, and the step ignores SIGTERM | the undo, after the stop timeout | `timeout` / `killed` / `KILL` (Ubuntu, 90 s later); `timeout` / `dumped` / `ABRT` (Fedora, 45 s later) | before; the network waited 95 s (Ubuntu) and 50 s (Fedora) |
| Failed start, with an undo that takes 20 s | the undo | `exit-code` / `exited` / `1` | before; **the network waited the 20 s** |
| `systemctl stop` | the undo | `success` / `exited` / `0` | n/a (a running host) |
| `systemctl restart` | the undo, then the step | as above | n/a |
| `systemctl stop` while the step is activating | the step is killed with SIGTERM, then the undo runs | `signal` / `killed` / `TERM`; the unit is left `failed` | n/a |
| `systemctl stop` after the step's environment file was removed | **nothing**: `Failed to spawn 'stop-post' task`, `Result=resources` | n/a | n/a |

Sources:

- Shutdowns: the "shutdown at the end of this boot" section of every block in
  `results/*-run2.txt` and `results/*-run3.txt`.
- The `Conflicts=` variant: `results/ubuntu-run2.txt:289-299` and
  `results/fedora-run2.txt:99-111`.
- Failures and timeouts: the `chain` blocks, `results/fedora-run1.txt:316-322`.
- SIGTERM ignored and the slow undo: `results/*-run3.txt`.
- The running host: [`results/live.txt`](results/live.txt).

The last row of the table also shows up in the boots themselves. When a later
scenario removed `prep`'s environment file while `prep` was still active, its
undo did not run at that boot's shutdown either. That is why some
`shape`/`shutdown` boots report one undo line instead of two; the journal of
the next boot shows `Failed to spawn 'stop-post' task` for `prep`.

Ubuntu's `nftables.service` carries `Before=network-pre.target
shutdown.target` and `Conflicts=shutdown.target`. Ubuntu ships Debian's
package unmodified (nftables 1.1.6-1, with no `ubuntu` suffix), so this is
Debian's unit file. Fedora's carries neither directive.
§5.2's sentence that the step "has the shape of Debian's `nftables.service`"
leaves out exactly the two directives that make an undo run at shutdown.

### 4. Does a newline survive `EnvironmentFile=`?

Yes, inside quotes. The results were identical on systemd 259 and 262; see
[`results/envfile.txt`](results/envfile.txt).

- A literal newline inside `"…"` or `'…'` survives.
- **Double quotes.** Writing every value in double quotes, with `\`, `"`, `$`
  and `` ` `` escaped, round-tripped all 22 awkward values byte for byte:
  - leading, trailing and only newlines;
  - the empty string;
  - spaces, tabs and CR;
  - both kinds of quote, backslashes and a trailing backslash;
  - `$HOME`, backticks, `#` and `;`;
  - non-ASCII, control characters;
  - a PEM block.
- In double quotes, `\n` stays two characters. Only `\\`, `\"`, `` \` ``, `\$`
  and backslash-newline are unescaped.
- **Single quotes** have no escape at all. The shell idiom `'it'\''s'` arrives
  as `it''s'`, so a value that contains `'` cannot be written that way.
- **An unterminated quote swallows the rest of the file.** It does so silently:
  the start succeeds, with no log line, and the variables after it are gone.
- **A file systemd cannot parse fails the step.** A value with invalid UTF-8,
  or with a NUL, makes systemd refuse the whole file: `Failed to load
  environment files`, the start is not spawned, and the result is `resources`.
  A key that starts with a digit, or contains `-`, is skipped with a log line
  and the rest of the file is still read.
- Unquoted, a trailing `\r` is dropped.
- To an unprivileged user, `systemctl show` reveals the file's path and an
  empty `Environment=`; the file itself is `0600`.
- The environment file is read again when each command is spawned, so
  `ExecStopPost=` gets the file as it is at stop time. This is inferred from
  the removal case in question 3; a changed value was not measured.

**What S1 adds to `environmentfile-at-boot`.** That spike measured whether an
environment file *exists* when a unit starts at boot, with and without `-`.
S1 measures the file's *content*:

- the parser, case by case;
- the encoder P1 would use, as a round trip;
- what a file systemd cannot parse does to the step;
- what removing the file does to `ExecStopPost=`.

### 5. Does a failed first step still let the second run?

Yes. In both `chain` boots on each host:

- `c1` failed (exit 1);
- `c2` timed out after 5 s;
- `c3` still ran, after both of them, in list order;
- `c3`'s exit 2 counted as success, and its write to fd 3 got `EBADF`;
- the network came up after `c3` (`results/fedora-run1.txt:308-326`, and
  `results/ubuntu-run1.txt:301-319`).

`After=` with no `Requires=` does what decision 6 says.

### 6. Initrd networking

A step in the real root cannot run before an interface that the initrd has
already configured.

- **On Ubuntu 26.04's cloud image this is the default.** It is not limited to
  network roots.
- **On Fedora 45 it is opt-in.** Run 2's `initrd` boot adds `dracut-network`,
  `--add network-manager` and `rd.neednet=1 ip=dhcp`. In that boot, 12 frames
  left before the real root's systemd started, and the step began with the link up and
  `tx=17` (`results/fedora-run2.txt:336-354`).

To run before the initrd's network, the step would have to be put into the
initrd:

- a dracut module that installs the command and its environment file;
- a unit ordered before the initrd's `network-pre.target` (the target exists
  there too);
- a rebuild of the initrd (`dracut -f`) whenever a step or a parameter changes.

That is per-distribution and slow, and it ties every apply to the initramfs
generator. It was not built. A doctor warning, together with the
documentation, is cheaper: the host's initrd carries a network module, which
`lsinitrd -m` shows, or the boot journal shows that the initrd configured a
link.

## What each result means for the RFC

The [log](../../.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md) carries one entry per row, each with
evidence and a proposal. In short:

| Row | Grade at `06d5d432` | What S1 found |
|---|---|---|
| 20 | `ASSUMED` | The `before-network` mapping holds where the real root brings up the network, and its `Wants=` is load-bearing. The "When" column overclaims on Ubuntu 26.04's stock cloud image, where the initrd configures the NIC. The mapping is not "the shape of Debian's `nftables.service`" at shutdown. `before-services` is confirmed. |
| 13 | `OPEN` | `ExecStopPost=` behaves as the row says for a failed start, a timeout, a stop and a restart, but not at shutdown in §5.2's shape. A slow undo holds the network. The environment file must outlive the stop. |
| 7 | `OPEN` | `TimeoutStartSec=` alone does not bound a step: a step that ignores SIGTERM adds the distribution's stop timeout (90 s or 45 s), and so does a slow undo. |
| 17 | `LOCKED` | Boot went on in every failure. "Its run is bounded by its timeout" did not hold for §5.2's rendering (see 7). Flagged to the author. |
| 8 | `OPEN` | Newlines survive with double quotes and four escapes. A value with NUL or invalid UTF-8 must be refused, because systemd refuses the whole file. |
| 6, 26 | `OPEN`, `ASSUMED` | The chain is confirmed. |
| 10 | `OPEN` | Stopping an activating step kills it, so waiting first is necessary. Polling `ActiveState` works. |
| 12 | `OPEN` | The marker skips the step, and a skipped unit is not failed. |
| 24 | `ASSUMED` | Exit 2 is success, and fd 3 gives `EBADF`. Confirmed. |
| 19 | `ASSUMED` | A oneshot with `RemainAfterExit=`, enabled and never started at install, ran at every boot and again on restart. |
| 9 | `OPEN` | A new warning is proposed: an interface was configured in the initrd. |
| §9, docs | — | nft's output hook does not stop DHCP or ARP. |

## Caveats

- **The network is QEMU's user mode.** Its DHCP server answers at once, and
  nothing on the wire is real except the guest's own frames. The ordering does
  not depend on it.
- **`network-online.target` comes about 20 s after the network manager starts,
  on both hosts.** That is the wait-online services on this network, and it is
  irrelevant to the ordering measured here.
- **Run 1 was made with an earlier `run.sh`.** That version rendered each next
  scenario with a `daemon-reload`, so the shutdown at the end of boot *k* ran
  under scenario *k+1*'s units. Run 1's shutdown sections are therefore not
  used. Every shutdown claim above comes from runs 2 and 3, which render with
  `--no-reload`. Run 1's directories are named `boot-NN-<scenario>-<n>`.
- **Run 1's kill-switch boots never finished, on either host.** The kill
  switch of that version blocked cloud-init's fetch of the seed, and sshd
  waits for cloud-init, so the run was stopped in that boot. Their ordering
  lines are valid; the rest of those boots is not. The rules now let TCP to the QEMU host through.
- **Run 2's `slowundo` and `ignoreterm` boots measured nothing new.** They ran
  the probe that was installed at provisioning, which did not have
  `S1_UNDO_SLEEP` or `S1_IGNORE_TERM` yet, so they measured a plain failure and
  a plain timeout. `run.sh` now reinstalls the probe at every preparation boot,
  and run 3 repeats both scenarios.
- **Runs 1 to 3 deleted a step's environment file before stopping it.** The
  harness's `clear_units` removed the files of steps still active, where
  §5.8 stops first. In three boots the next scenario did not render the prep
  step again, so that shutdown stopped it without its undo: run 2's
  `p2-boot-03-shape` and `p2-boot-07-shutdown` on Ubuntu and
  `p2-boot-03-shutdown` on Fedora. That is the `Failed to spawn 'stop-post'`
  that `results/live.txt:69` provokes on purpose, and the table above counts
  only shutdowns that found the file. Where the next scenario rendered a step
  again, its undo read the new file. Only one differed: Fedora's
  `p2-boot-03-shutdown` read the kill switch's, whose `S1_NFT` acts after the
  undo has printed. `clear_units` now stops each step first.
- **The preparation boots after provisioning run without the seed.** Without
  it, cloud-init stays off for that boot, so sshd does not wait for a seed that
  the previous scenario's kill switch might block. That boot is not measured.
- **In `results/live.txt`, the journal excerpt after "wait for the run to
  end"** reads the unit's whole journal on that disk: run 1's live test first,
  then run 2's.
- **Not measured:**
  - an undo that fails;
  - a parameter changing between the start and the stop;
  - an `egress` hook;
  - a host that uses ifupdown or netplan with NetworkManager.

## Pinning

| Image | sha256 | Signed by |
|---|---|---|
| `https://cloud-images.ubuntu.com/releases/26.04/release/ubuntu-26.04-server-cloudimg-amd64.img` | `28e6cfe70a195c262710462f8047639f7948b48adcb4a3f1417fe1a53850ab6d` | UEC Image Automatic Signing Key, `D2EB 4462 6FDD C30B 513D 5BB7 1A5D 6C4C 7DB8 7C81` (`SHA256SUMS.gpg`) |
| `https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/x86_64/images/Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2` | `50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0` | Fedora (45), `4F50 A611 4CD5 C697 6A7F 1179 655A 4B02 F577 861E` (the signed `CHECKSUM`) |

Ubuntu's `releases/26.04/release/` path moves to the next point release. A
re-run against a different image is a different experiment: record its numbers
next to these, and do not assume these carry over.
