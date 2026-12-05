#!/usr/bin/env python3
"""Summarizes run.sh's boots: report.py WORKDIR [PREFIX] > results/<file>.txt

PREFIX selects the boot directories of one run: boot- for the first run on
each image, p2-boot- and p3-boot- for the second and third.

Per boot, from three independent sources:

  events.log   serial lines and mirrored frames, one host clock (harness.py)
  boot.pcap    QEMU's own filter-dump of the same netdev, read with tcpdump
  collect.txt  the guest's systemd timestamps (CLOCK_MONOTONIC, microseconds)

Run with python3 -I. It reads only files under WORKDIR.
"""

import glob
import os
import re
import subprocess
import sys

GUEST_MAC = "52:54:00:12:34:56"
BEFORE_NETWORK = ("probe", "c1", "c2", "c3")
MANAGERS = ("systemd-networkd.service", "NetworkManager.service")
# systemd 259 brackets console lines in OSC 3008 context sequences, which the
# harness's CSI filter leaves; drop them and any other control byte.
OSC = re.compile(r"\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b\[!p|[\x00-\x08\x0b-\x1f\x7f]")


def events(path):
    out = []
    for line in open(path, encoding="utf-8", errors="replace"):
        parts = OSC.sub("", line.rstrip("\n")).split(" ", 2)
        if len(parts) == 3:
            out.append((float(parts[0]), parts[1], parts[2]))
    return out


def first(evs, pred, after=-1.0):
    for e in evs:
        if e[0] > after and pred(e):
            return e
    return None


def units(collect):
    """systemctl show lines from collect.txt, by unit id."""
    res = {}
    for line in collect.splitlines():
        if line.startswith("Id="):
            d = dict(kv.split("=", 1) for kv in line.split() if "=" in kv)
            res[d["Id"]] = d
    return res


def mono(d, key):
    v = d.get(key, "0") if d else "0"
    return int(v) / 1e6 if v.isdigit() and v != "0" else None


def pcap_out(path):
    if not os.path.exists(path):
        return None, None, []
    r = subprocess.run(["tcpdump", "-r", path, "-nn", "-e", "-tt", "ether", "src", GUEST_MAC],
                       capture_output=True, text=True)
    lines = r.stdout.splitlines()
    return len(lines), (lines[0] if lines else ""), [float(x.split(" ", 1)[0]) for x in lines]


def read_delay(out, pcap_t, lo, hi):
    """The most the harness read a mirrored frame late, for frames in [lo, hi].

    QEMU stamps the dump as the frame passes; the harness stamps the mirror when
    it reads it. Their difference, less its smallest value in the boot, is how
    late the read came, so it bounds the error of any interval timed against a
    frame."""
    if not pcap_t or len(pcap_t) != len(out):
        return None
    d = [e[0] - t for e, t in zip(out, pcap_t)]
    low = min(d)
    return max((x - low for x, e in zip(d, out) if lo <= e[0] <= hi), default=0.0)


def fmt(t):
    return "-" if t is None else "%.3f" % t


def boot_report(d):
    name = os.path.basename(d)
    evs = events(os.path.join(d, "events.log"))
    serial = [e for e in evs if e[1] == "S"]
    out = [e for e in evs if e[1] == "F" and e[2].startswith("out ")]
    collect = open(os.path.join(d, "collect.txt")).read() if os.path.exists(
        os.path.join(d, "collect.txt")) else ""
    u = units(collect)

    initrd = first(serial, lambda e: "Running in initrd" in e[2])
    # The initrd reaches its switch-root target, then initrd-switch-root.service
    # pivots; the real root's systemd announces itself with "Welcome to". The
    # initrd prints a "Welcome to" of its own, hence the first one after.
    switch = first(serial, lambda e: "Reached target initrd-switch-root.target" in e[2])
    if switch:
        switch = first(serial, lambda e: e[2].startswith("Welcome to"), after=switch[0]) or switch
    root_t = switch[0] if switch else 0.0
    shut = first(serial, lambda e: "Stopped target multi-user.target" in e[2])
    shut_t = shut[0] if shut else float("inf")

    def ends(step):
        return [e for e in serial if e[0] > root_t and e[0] < shut_t and
                # the status line may cut the name after the dot: "s1demo.boot-c1.…"
                ("s1demo.boot-%s." % step) in e[2] and
                ("Finished " in e[2] or "Failed to start " in e[2])]

    def own_end(step):
        # The step's own last line, for when systemd printed no status line
        # (it stops once the boot is up, as in the Wants= control).
        return [e for e in serial if e[0] > root_t and e[0] < shut_t and
                e[2].startswith("S1 %s done" % step)]

    bn = [e for s in BEFORE_NETWORK for e in ends(s)] or \
        [e for s in BEFORE_NETWORK for e in own_end(s)]
    bn_done = max((e[0] for e in bn), default=None)
    mgr = first(serial, lambda e: any(("Starting %s" % m) in e[2] for m in MANAGERS), after=root_t)
    out_root = first(out, lambda e: True, after=root_t)
    before_done = sum(1 for e in out if bn_done is not None and e[0] < bn_done)
    before_root = sum(1 for e in out if switch and e[0] < root_t)
    n_pcap, pcap_first, pcap_t = pcap_out(os.path.join(d, "boot.pcap"))
    delay = (read_delay(out, pcap_t, 0, float("inf")),
             read_delay(out, pcap_t, root_t, mgr[0] + 1 if mgr else root_t),
             read_delay(out, pcap_t, shut_t, float("inf")))

    lines = ["", "### " + name, ""]
    lines.append("initrd: %s; interface traffic before the switch to the real root: %d frames out"
                 % ("yes" if initrd else "no", before_root))
    lines.append("host clock (s since QEMU start):")
    lines.append("  first frame out ............... %s  %s" % (fmt(out[0][0] if out else None),
                                                             out[0][2] if out else ""))
    lines.append("  real root reached ............. %s  (its systemd's \"Welcome to\" line)"
                 % fmt(root_t if switch else None))
    lines.append("  last before-network step ended  %s  (systemd's status line on the serial console,"
                 " or the step's own last line where systemd printed none)" % fmt(bn_done))
    lines.append("  network manager starting ...... %s  %s" % (fmt(mgr[0] if mgr else None),
                                                             mgr[2][:60] if mgr else ""))
    lines.append("  first frame out in real root .. %s  %s" % (fmt(out_root[0] if out_root else None),
                                                             out_root[2] if out_root else ""))
    lines.append("  frames out before the step ended: %d" % before_done)
    lines.append("filter-dump pcap: %s guest frames (mirror saw %d); first: %s" % (
        n_pcap, len(out), (pcap_first or "")[:110]))
    lines[-1] += "; mirror read late by at most %s ms (%s ms from the real root to 1 s after" \
        " the manager started, %s ms from the shutdown on)" % tuple(
            "-" if x is None else "%.1f" % (x * 1000) for x in delay)

    if u:
        steps = sorted(k for k in u if k.startswith("s1demo.boot-"))
        netpre = mono(u.get("network-pre.target"), "ActiveEnterTimestampMonotonic")
        mgr_u = next((u[m] for m in MANAGERS
                      if mono(u.get(m), "InactiveExitTimestampMonotonic") is not None), None)
        lines.append("guest clock (s since kernel start, systemctl show):")
        for s in steps:
            lines.append("  %-28s exit %s  active %s  result=%s status=%s condition=%s" % (
                s, fmt(mono(u[s], "ExecMainExitTimestampMonotonic")),
                fmt(mono(u[s], "ActiveEnterTimestampMonotonic")), u[s].get("Result"),
                u[s].get("ExecMainStatus"), u[s].get("ConditionResult")))
        lines.append("  network-pre.target reached   %s" % fmt(netpre))
        if mgr_u:
            lines.append("  %-28s starting %s  started %s" % (
                mgr_u["Id"], fmt(mono(mgr_u, "InactiveExitTimestampMonotonic")),
                fmt(mono(mgr_u, "ActiveEnterTimestampMonotonic"))))
        for k in ("docker.service", "s1demo.service", "network-online.target"):
            if u.get(k, {}).get("LoadState") == "loaded":
                lines.append("  %-28s active %s" % (k, fmt(mono(u[k], "ActiveEnterTimestampMonotonic"))))

    s1 = [e for e in serial if e[2].startswith("S1 ") or
          ("s1demo" in e[2] and ("Finished" in e[2] or "Failed" in e[2] or "Stopped s1demo" in e[2]))]
    lines.append("steps on the serial console (host clock):")
    for e in s1:
        lines.append("  %8.3f  %s" % (e[0], e[2][:260]))

    if shut:
        tail = [e for e in serial if e[0] >= shut_t and (
            "S1 " in e[2] or any(("Stopped %s" % m) in e[2] for m in MANAGERS) or
            "Stopped target network-pre.target" in e[2] or "Stopped target network.target" in e[2] or
            "Stopped s1demo" in e[2] or "reboot: " in e[2])]
        last_out = [e for e in out if e[0] >= shut_t]
        lines.append("shutdown at the end of this boot (host clock):")
        for e in tail:
            lines.append("  %8.3f  %s" % (e[0], e[2][:260]))
        if last_out:
            lines.append("  %8.3f  last frame out: %s" % (last_out[-1][0], last_out[-1][2]))
        undo = [e for e in tail if " undo " in e[2]]
        lines.append("  undo lines at shutdown: %d" % len(undo))
    return "\n".join(lines)


def main():
    work = sys.argv[1]
    prefix = sys.argv[2] if len(sys.argv) > 2 else ""
    print("# RFC 0075 S1 boots: %s %s" % (os.path.basename(os.path.normpath(work)), prefix))
    for d in sorted(glob.glob(os.path.join(work, prefix + "*"))):
        name = os.path.basename(d)
        if "boot-" not in name or "provision" in name or "-prep" in name:
            continue
        print(boot_report(d))


if __name__ == "__main__":
    main()
