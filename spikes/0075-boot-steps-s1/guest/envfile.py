#!/usr/bin/env python3
"""RFC 0075 S1 item 4: does a value holding a newline survive EnvironmentFile=?

Run as root in the guest: python3 -I envfile.py

Part 1 feeds systemd's environment-file parser one file per case and prints
what the service received, the start's exit status, and what the manager
logged about the file. Part 2 renders a set of awkward values with the
encoder P1 would use, starts one service with the file, and compares every
value it received byte for byte.

Each case runs as a transient service (systemd-run -p EnvironmentFile=),
which goes through the same exec-time loader as a unit file's
EnvironmentFile= line. The service prints its environment with env -0.
"""

import os
import subprocess
import time

DIR = "/var/lib/s1demo/envtest"
os.makedirs(DIR, mode=0o700, exist_ok=True)
seq = [0]


def start(content):
    seq[0] += 1
    unit = "s1env-%d-%d" % (os.getpid(), seq[0])
    path = os.path.join(DIR, unit + ".env")
    with open(path, "wb") as f:
        f.write(content)
    os.chmod(path, 0o600)
    since = "@%d" % (time.time() - 1)
    r = subprocess.run(["systemd-run", "--quiet", "--wait", "--pipe", "--collect",
                        "--unit", unit, "-p", "EnvironmentFile=" + path,
                        "--", "/usr/bin/env", "-0"], capture_output=True)
    time.sleep(0.3)
    log = subprocess.run(["journalctl", "--no-pager", "-o", "cat", "--since", since,
                          "-g", unit], capture_output=True, text=True).stdout
    env = {}
    for kv in r.stdout.split(b"\0"):
        if b"=" in kv:
            k, v = kv.split(b"=", 1)
            env[k.decode()] = v
    os.unlink(path)
    notes = [l for l in log.splitlines() if "Deactivated" not in l and "Finished" not in l
             and "Started" not in l and "Consumed" not in l and not l.startswith("SERVICE_")]
    return r.returncode, env, notes


CASES = [
    ("double-quoted, literal newline", b'V="line1\nline2"\nW=after\n'),
    ("single-quoted, literal newline", b"V='line1\nline2'\nW=after\n"),
    ("unquoted, backslash then newline", b"V=line1\\\nline2\nW=after\n"),
    ("double-quoted, backslash-n (two characters)", b'V="line1\\nline2"\nW=after\n'),
    ("unquoted, backslash-n (two characters)", b"V=line1\\nline2\nW=after\n"),
    ("single-quoted, the shell idiom for a quote", b"V='it'\\''s'\nW=after\n"),
    ("text after a closing quote", b'V="a"b\nW=after\n'),
    ("double quote never closed", b'V="abc\nW=after\n'),
    ("single quote never closed", b"V='abc\nW=after\n"),
    ("invalid UTF-8 in a value", b"V=\xff\xfe\nW=after\n"),
    ("NUL in a value", b"V=a\x00b\nW=after\n"),
    ("key starting with a digit, key with a dash", b"1V=x\nV-W=y\nW=after\n"),
    ("CRLF line endings", b"V=value\r\nW=after\r\n"),
]

print("== part 1: the parser, case by case")
for name, content in CASES:
    rc, env, notes = start(content)
    print("-- %s\n   file: %r\n   exit=%d V=%r W=%r" % (name, content, rc, env.get("V"), env.get("W")))
    for k in env:
        if k not in ("V", "W") and (k.startswith("V") or k.startswith("1")):
            print("   also set: %s=%r" % (k, env[k]))
    for n in notes:
        print("   manager: " + n)


def encode(v):
    """Double quotes; escape the four characters systemd unescapes in them."""
    for ch in ("\\", '"', "$", "`"):
        v = v.replace(ch, "\\" + ch)
    return '"' + v + '"'


VALUES = [
    "line1\nline2",
    "trailing newline\n",
    "\nleading newline",
    "\n\n",
    "",
    "  leading and trailing spaces  ",
    "\ttab\t",
    "carriage\rreturn",
    'double "quote"',
    "single 'quote'",
    "back\\slash",
    "ends with a backslash\\",
    "backslash before a newline\\\nnext",
    "dollar $HOME ${HOME}",
    "back`tick`",
    "# not a comment",
    "; not a comment",
    "key=value",
    "unicode \u00fc \u65e5\u672c",
    "literal \\n, not a newline",
    "control \x01 \x1b[31m",
    "-----BEGIN KEY-----\nAAAA\nBBBB\n-----END KEY-----\n",
]

print("\n== part 2: round trip through the double-quoting encoder")
content = "".join("P_%d=%s\n" % (i, encode(v)) for i, v in enumerate(VALUES)).encode()
rc, env, notes = start(content)
print("exit=%d" % rc)
bad = 0
for i, v in enumerate(VALUES):
    got = env.get("P_%d" % i)
    ok = got == v.encode()
    bad += not ok
    print("%-4s %r%s" % ("ok" if ok else "FAIL", v, "" if ok else "  got %r" % got))
for n in notes:
    print("manager: " + n)
print("round trip: %d of %d values exact" % (len(VALUES) - bad, len(VALUES)))

print("\n== part 2b: the same values single-quoted (no escapes exist there)")
sq = [v for v in VALUES if "'" not in v]
content = "".join("Q_%d='%s'\n" % (i, v) for i, v in enumerate(sq)).encode()
rc, env, notes = start(content)
bad = sum(env.get("Q_%d" % i) != v.encode() for i, v in enumerate(sq))
print("exit=%d; %d of %d values without a single quote exact; %d values hold one and "
      "cannot be written" % (rc, len(sq) - bad, len(sq), len(VALUES) - len(sq)))
for i, v in enumerate(sq):
    if env.get("Q_%d" % i) != v.encode():
        print("FAIL %r got %r" % (v, env.get("Q_%d" % i)))
