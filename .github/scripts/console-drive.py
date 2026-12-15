#!/usr/bin/env python3
"""Drive `morzer tui` at a pseudo-terminal, as an operator's keys would.

Used by acceptance.sh to delegate actions through the console (RFC 0073 T15).

    console-drive.py STEP... -- ARGV...

Each STEP is one of:
    wait=TEXT    wait until TEXT is drawn after the last key; a run of spaces
                 in TEXT is any run of blanks, since the console styles a key
                 apart from its label and moves the cursor over blanks
    key=K        press K; \\r is Enter
    pick=TEXT    type TEXT into the palette's filter, a key at a time; the
                 Enter that follows takes the first row it keeps

The console is started as the session leader of a fresh terminal, so the
terminal is its controlling terminal. On a step that times out, everything the
console drew is written to stderr and the exit is 1. Otherwise the exit is the
console's.
"""
import fcntl
import os
import pty
import re
import select
import signal
import struct
import sys
import termios
import time

TIMEOUT = 120.0

sep = sys.argv.index("--")
steps, argv = sys.argv[1:sep], sys.argv[sep + 1:]

pid, fd = pty.fork()
if pid == 0:
    # A terminal an operator has: nothing here may say "do not draw", as CI
    # does where this runs.
    for name in ("CI", "COLUMNS", "INVOCATION_ID"):
        os.environ.pop(name, None)
    os.environ["TERM"] = "xterm-256color"
    os.execvp(argv[0], argv)
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 50, 140, 0, 0))

drawn = b""
since = 0


def pump(seconds):
    """Read for up to seconds, answering a terminal's queries as one would."""
    global drawn
    end = time.time() + seconds
    while time.time() < end:
        ready, _, _ = select.select([fd], [], [], 0.05)
        if not ready:
            continue
        try:
            data = os.read(fd, 65536)
        except OSError:
            return False
        if not data:
            return False
        if b"\x1b]11;?" in data:
            os.write(fd, b"\x1b]11;rgb:0000/0000/0000\x1b\\")
        if b"\x1b[6n" in data:
            os.write(fd, b"\x1b[1;1R")
        drawn += data
    return True


def text(start=0):
    s = drawn[start:].decode(errors="replace")
    # Bubble Tea v2 moves the cursor over a blank run instead of writing
    # spaces, so a move reads as the gap it leaves.
    s = re.sub(r"\x1b\[(\d*)C", lambda m: " " * int(m.group(1) or 1), s)
    s = re.sub(r"\x1b\[[0-9;]*[GH]", " ", s)
    return re.sub(r"\x1b\[[0-9;?]*[ -/]*[@-~]", "", s)


def fail(why):
    sys.stderr.write(f"console-drive: {why}\n--- the console drew ---\n{text()}\n")
    try:
        os.kill(pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    sys.exit(1)


def wait_for(pattern):
    end = time.time() + TIMEOUT
    while time.time() < end:
        found = re.search(pattern, text(since))
        if found:
            return found
        if not pump(0.2):
            break
    fail(f"never drew {pattern!r}")


def press(key):
    global since
    since = len(drawn)
    os.write(fd, key.encode().decode("unicode_escape").encode())
    pump(0.1)


for step in steps:
    kind, _, arg = step.partition("=")
    if kind == "wait":
        wait_for(r"\s+".join(map(re.escape, re.split(" +", arg))))
    elif kind == "key":
        press(arg)
    elif kind == "pick":
        for key in arg:
            press(key)
    else:
        fail(f"unknown step {step!r}")

end = time.time() + TIMEOUT
while time.time() < end:
    pump(0.2)
    done, status = os.waitpid(pid, os.WNOHANG)
    if done:
        sys.exit(os.waitstatus_to_exitcode(status))
fail("the console did not end")
