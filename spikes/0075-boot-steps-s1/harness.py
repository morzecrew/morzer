#!/usr/bin/env python3
"""Boots a QEMU guest once and timestamps what leaves it, on one host clock.

Usage: harness.py OUTDIR TIMEOUT -- qemu-system-x86_64 ARGS...

The QEMU arguments must include:

    -chardev socket,id=ser0,host=127.0.0.1,port={serial} -serial chardev:ser0
    -chardev socket,id=mir0,host=127.0.0.1,port={mirror}
    -object filter-mirror,id=m0,netdev=<netdev>,queue=all,outdev=mir0

This process listens on two loopback ports before QEMU starts, substitutes
them for {serial} and {mirror}, and QEMU connects as a client. Every serial
line and every mirrored frame is written to OUTDIR/events.log as
"<seconds since QEMU was started> S <line>" or "<seconds> F <in|out>
<summary>". The two streams share this process's
monotonic clock, which is the point: the guest's serial console says when a
step finished, the mirrored frames say when the first packet left, and no
clock in the guest is involved in comparing them.

filter-mirror's wire format (net/filter-mirror.c, vnet_hdr off): a 4-byte
big-endian length, then the Ethernet frame.

Run with python3 -I. It reads nothing but the two sockets QEMU writes.
"""

import os
import re
import signal
import socket
import struct
import subprocess
import sys
import threading
import time

GUEST_MAC = bytes.fromhex("525400123456")  # the -device mac= run.sh passes
ANSI = re.compile(rb"\x1b\[[0-9;?]*[A-Za-z]")


def summarize(frame):
    """One line for a frame: protocol, and the field that names the packet."""
    if len(frame) < 14:
        return "short"
    etype = struct.unpack("!H", frame[12:14])[0]
    p = frame[14:]
    if etype == 0x0806 and len(p) >= 28:
        op = struct.unpack("!H", p[6:8])[0]
        return "arp %s %s>%s" % ({1: "who-has", 2: "reply"}.get(op, op),
                                 socket.inet_ntoa(p[14:18]), socket.inet_ntoa(p[24:28]))
    if etype == 0x0800 and len(p) >= 20:
        ihl = (p[0] & 15) * 4
        proto = p[9]
        src, dst = socket.inet_ntoa(p[12:16]), socket.inet_ntoa(p[16:20])
        l4 = p[ihl:]
        if proto in (6, 17) and len(l4) >= 4:
            sp, dp = struct.unpack("!HH", l4[:4])
            name = "tcp" if proto == 6 else "udp"
            extra = ""
            if proto == 17 and {sp, dp} & {67, 68}:
                bootp = l4[8:]
                opts = bootp[240:]
                i = 0
                while i + 1 < len(opts) and opts[i] != 255:
                    if opts[i] == 0:
                        i += 1
                        continue
                    if opts[i] == 53:
                        extra = " dhcp-" + {1: "discover", 2: "offer", 3: "request", 4: "decline",
                                            5: "ack", 6: "nak", 7: "release", 8: "inform"}.get(opts[i + 2], "?")
                        break
                    i += 2 + opts[i + 1]
            return "ipv4 %s %s:%d>%s:%d%s" % (name, src, sp, dst, dp, extra)
        return "ipv4 proto=%d %s>%s" % (proto, src, dst)
    if etype == 0x86DD and len(p) >= 40:
        nh = p[6]
        src = socket.inet_ntop(socket.AF_INET6, p[8:24])
        dst = socket.inet_ntop(socket.AF_INET6, p[24:40])
        l4 = p[40:]
        if nh == 0 and len(l4) >= 8:  # hop-by-hop (MLD carries one)
            nh, l4 = l4[0], l4[(l4[1] + 1) * 8:]
        if nh == 58 and l4:
            t = {133: "router-solicit", 134: "router-advert", 135: "neighbor-solicit",
                 136: "neighbor-advert", 143: "mldv2-report"}.get(l4[0], "type=%d" % l4[0])
            return "ipv6 icmp6 %s %s>%s" % (t, src, dst)
        if nh == 17 and len(l4) >= 4:
            sp, dp = struct.unpack("!HH", l4[:4])
            return "ipv6 udp %s:%d>%s:%d" % (src, sp, dst, dp)
        return "ipv6 nh=%d %s>%s" % (nh, src, dst)
    return "ethertype=0x%04x" % etype


def main():
    out, timeout = sys.argv[1], float(sys.argv[2])
    qemu = sys.argv[sys.argv.index("--") + 1:]
    log = open(os.path.join(out, "events.log"), "w", buffering=1)
    lock = threading.Lock()
    t0 = time.monotonic()

    def emit(kind, text):
        with lock:
            log.write("%.6f %s %s\n" % (time.monotonic() - t0, kind, text))

    listeners = {}
    for name in ("serial", "mirror"):
        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        s.bind(("127.0.0.1", 0))
        s.listen(1)
        listeners[name] = s
    ports = {name: s.getsockname()[1] for name, s in listeners.items()}
    qemu = [a.replace("{serial}", str(ports["serial"])).replace("{mirror}", str(ports["mirror"]))
            for a in qemu]

    emit("H", "qemu start wall=%.6f" % time.time())
    proc = subprocess.Popen(qemu, stdout=open(os.path.join(out, "qemu.out"), "w"),
                            stderr=subprocess.STDOUT)
    # run.sh's cleanup signals this process; QEMU must not outlive it.
    signal.signal(signal.SIGTERM, lambda *_: (proc.kill(), sys.exit(1)))
    conns = {}
    for name, s in listeners.items():
        s.settimeout(30)
        conns[name], _ = s.accept()

    def serial():
        buf = b""
        while True:
            data = conns["serial"].recv(4096)
            if not data:
                break
            buf += data
            while True:
                m = re.search(rb"[\r\n]", buf)
                if not m:
                    break
                line, buf = buf[:m.start()], buf[m.end():]
                line = ANSI.sub(b"", line).strip()
                if line:
                    emit("S", line.decode("utf-8", "replace"))

    def mirror():
        c = conns["mirror"]
        f = c.makefile("rb")
        while True:
            hdr = f.read(4)
            if len(hdr) < 4:
                break
            (n,) = struct.unpack("!I", hdr)
            frame = f.read(n)
            if len(frame) < n:
                break
            direction = "out" if frame[6:12] == GUEST_MAC else "in"
            emit("F", "%s %s" % (direction, summarize(frame)))

    threads = [threading.Thread(target=serial, daemon=True),
               threading.Thread(target=mirror, daemon=True)]
    for t in threads:
        t.start()
    try:
        rc = proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        proc.kill()
        rc = proc.wait()
        emit("H", "qemu killed after %ss" % timeout)
    for t in threads:
        t.join(timeout=5)
    emit("H", "qemu exit rc=%s" % rc)


if __name__ == "__main__":
    main()
