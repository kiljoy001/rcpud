#!/usr/bin/env python3
"""
9front VM control for agents.

Exposes a QEMU-hosted 9front machine over MCP so an agent can boot it, run
commands, look at the screen, open rio windows, and type into them.  Rio is
pointer-driven, so a person without a mouse cannot open a window; an agent can,
by asking rio's own window-control files for one.

Two channels are used, for different jobs:

  VGA console     the machine's real console, and the one rio must own.  It is
                  driven with QEMU's sendkey, which is enough for the one
                  command that starts everything else.
  serial (COM1)   a second, independent shell.  Once booted, the guest runs a
                  small respawn loop around `rc </dev/eia0 >/dev/eia0 >[2=1]`;
                  all automation goes over this channel, where commands are
                  exact and rio cannot steal them.

Why not make the serial port the kernel console (console=0)?  Rio reads its
keyboard from /dev/kbd, and with console=0 the serial bytes are delivered to
that same queue, so rio steals the shell's input.  Keeping VGA as the console
avoids the conflict entirely: rio gets the VGA keyboard, while COM1 remains a
plain character device for the automation shell.

Tools:
  vm_status                      - is it running, where, which image
  vm_start(mode="rio")           - launch QEMU and bring 9front up
  vm_stop                        - power it off
  vm_reboot(mode="rio")          - power cycle and boot again
  vm_boot(mode="rio")            - drive a running VM through login and VGA
  vm_screen                      - PNG of the guest display
  vm_console(cmd)                - run an rc command, return output and status
  vm_send(text)                  - raw bytes to the serial console
  vm_read(timeout)               - drain pending console output
  vm_window(cmd, rect)           - open a rio window running cmd
  vm_type(text, enter=False)     - type ASCII into the focused window
  vm_key(keys)                   - e.g. "ret", "ctrl-c", "shift-3"
  vm_click(x, y, button="left")  - click in a window
  vm_move(x, y)                  - absolute pointer move
  vm_drag(x1, y1, x2, y2)        - press, move, release

The pointer is injected by writing absolute "A x y buttons" events to the
guest's /dev/mousein.  That is exact and does not depend on the emulated PS/2
mouse, which is unreliable while the VGA console owns the i8042.
"""

import json
import os
import re
import shutil
import socket
import struct
import subprocess
import threading
import time
import zlib
from typing import Optional

from mcp.server.fastmcp import FastMCP, Image

mcp = FastMCP("9front-vm")

RUN = os.environ.get("NINEFRONT_RUN", os.path.join("/tmp", "9front-vm." + os.environ.get("USER", "user")))
IMAGE = os.path.expanduser(os.environ.get("NINEFRONT_IMAGE", "~/VMs/9front.raw"))
QMP_PATH = os.path.join(RUN, "qmp.sock")
SERIAL_PATH = os.path.join(RUN, "serial.sock")
PIDFILE = os.path.join(RUN, "pid")

VNC_ADDR = os.environ.get("NINEFRONT_VNC", "127.0.0.1:2")
HOSTFWD_PORT = int(os.environ.get("NINEFRONT_HOSTFWD_PORT", "17109"))
GUEST_W, GUEST_H = 1024, 768


# ---------------------------------------------------------------------------
# QMP
# ---------------------------------------------------------------------------

class QMP:
    """One QMP connection.  QMP is request/response, so per-call is simplest."""

    def __init__(self, path: str = QMP_PATH) -> None:
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(15)
        self.sock.connect(path)
        self.f = self.sock.makefile("rwb")
        self._read()                       # greeting
        self.cmd("qmp_capabilities")

    def _read(self) -> dict:
        while True:
            line = self.f.readline()
            if not line:
                raise RuntimeError("QMP closed")
            msg = json.loads(line)
            if "event" in msg:
                continue
            return msg

    def cmd(self, name: str, **args):
        req = {"execute": name}
        if args:
            req["arguments"] = args
        self.f.write((json.dumps(req) + "\n").encode())
        self.f.flush()
        resp = self._read()
        if "error" in resp:
            raise RuntimeError("%s: %s" % (name, resp["error"].get("desc")))
        return resp.get("return")

    def hmp(self, line: str) -> str:
        return self.cmd("human-monitor-command", **{"command-line": line})

    def close(self) -> None:
        try:
            self.f.close()
            self.sock.close()
        except OSError:
            pass


def qmp() -> QMP:
    if not os.path.exists(QMP_PATH):
        raise RuntimeError("VM is not running (no QMP socket at %s)" % QMP_PATH)
    try:
        return QMP()
    except (ConnectionRefusedError, FileNotFoundError) as e:
        raise RuntimeError("cannot talk to QMP at %s: %s" % (QMP_PATH, e))


def running() -> bool:
    try:
        pid = int(open(PIDFILE).read().strip())
    except (OSError, ValueError):
        return False
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


# ---------------------------------------------------------------------------
# Serial console
# ---------------------------------------------------------------------------

class Console:
    """A long-lived serial connection with a reader thread.

    Output accumulates in a buffer; reads advance a cursor so that a command's
    result can be matched without losing earlier boot text.
    """

    def __init__(self, path: str = SERIAL_PATH) -> None:
        self.path = path
        self.sock: Optional[socket.socket] = None
        self.thread: Optional[threading.Thread] = None
        self.buf = ""
        self.cursor = 0
        self.lock = threading.Condition()
        self.closed = True

    def connect(self, timeout: float = 20.0) -> None:
        self.close()
        deadline = time.time() + timeout
        while True:
            if not os.path.exists(self.path):
                if time.time() > deadline:
                    raise RuntimeError("no serial socket at %s" % self.path)
                time.sleep(0.1)
                continue
            try:
                s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                s.connect(self.path)
                break
            except OSError:
                s.close()
                if time.time() > deadline:
                    raise
                time.sleep(0.1)
        s.settimeout(0.5)
        self.sock = s
        self.closed = False
        self.thread = threading.Thread(target=self._reader, daemon=True)
        self.thread.start()

    def _reader(self) -> None:
        assert self.sock is not None
        while not self.closed:
            try:
                data = self.sock.recv(4096)
            except socket.timeout:
                continue
            except OSError:
                break
            if not data:
                break
            with self.lock:
                self.buf += data.decode("utf-8", "replace")
                if len(self.buf) > 1 << 20:
                    drop = len(self.buf) - (1 << 19)
                    self.buf = self.buf[drop:]
                    self.cursor = max(0, self.cursor - drop)
                self.lock.notify_all()

    def close(self) -> None:
        self.closed = True
        if self.sock is not None:
            try:
                self.sock.close()
            except OSError:
                pass
            self.sock = None
        if self.thread is not None and self.thread.is_alive():
            self.thread.join(timeout=2)
        self.thread = None

    # -- I/O ---------------------------------------------------------------

    def write(self, text: str) -> None:
        if self.sock is None or self.closed:
            raise RuntimeError("serial console is not connected")
        # The emulated 16550 has a 16-byte FIFO and QEMU's unix chardev is not
        # rate-limited, so a long line sent in one burst can lose bytes.  Feed
        # it in small pieces at roughly the configured baud rate.
        data = text.encode()
        for i in range(0, len(data), 16):
            self.sock.sendall(data[i:i + 16])
            time.sleep(0.003)

    def drain(self) -> str:
        with self.lock:
            out = self.buf[self.cursor:]
            self.cursor = len(self.buf)
            return out

    def expect(self, pattern: str, timeout: float) -> tuple[bool, str]:
        """Wait for regex. Returns (matched, text-from-cursor-through-match)."""
        rx = re.compile(pattern, re.MULTILINE)
        deadline = time.time() + timeout
        with self.lock:
            while True:
                m = rx.search(self.buf, self.cursor)
                if m:
                    out = self.buf[self.cursor:m.end()]
                    self.cursor = m.end()
                    return True, out
                remaining = deadline - time.time()
                if remaining <= 0:
                    out = self.buf[self.cursor:]
                    self.cursor = len(self.buf)
                    return False, out
                self.lock.wait(min(remaining, 0.2))

    def command(self, cmd: str, timeout: float = 60.0) -> dict:
        """Run one rc command and wait for a unique end marker.

        The marker is echoed on its own line, which is distinguishable from the
        console's echo of the command itself (that echo shares a line with the
        prompt).
        """
        self.drain()
        time.sleep(0.05)
        seq = int(time.time() * 1000) % 1000000
        marker = "__rc%d__" % seq
        self.write(cmd.rstrip("\n") + "\n")
        time.sleep(0.15)
        self.write("echo %s $status\n" % marker)

        deadline = time.time() + timeout
        collected = ""
        while True:
            matched, out = self.expect(r"(?m)^%s(?:[^\r\n]*)\r?$" % re.escape(marker),
                                        max(0.1, min(2.0, deadline - time.time())))
            collected += out
            if matched:
                break
            if time.time() >= deadline:
                return {
                    "ok": False,
                    "output": clean_output(collected, cmd, marker),
                    "error": "timed out waiting for rc to finish",
                }
        status = ""
        for line in collected.replace("\r\n", "\n").split("\n"):
            if line.startswith(marker):
                status = line[len(marker):].strip()
        return {
            "ok": True,
            "output": clean_output(collected, cmd, marker),
            "status": status,
        }


def clean_output(text: str, cmd: str, marker: str) -> str:
    lines = text.replace("\r\n", "\n").split("\n")
    # Everything from the marker's own output line onwards is framing.
    cut = next((i for i, l in enumerate(lines) if l.startswith(marker)), len(lines))
    lines = lines[:cut]
    # Drop the echoed marker command, if this console echoes input.
    lines = [l for l in lines if marker not in l]
    # Drop the echoed command too.  The serial shell is not a tty, so it does
    # not echo; an interactive console line starts with the command.
    if lines and cmd.split("\n")[0] in lines[0]:
        lines = lines[1:]
    while lines and (lines[-1] == "" or lines[-1].endswith("term% ")):
        lines.pop()
    return "\n".join(lines)


_con: Optional[Console] = None


def console() -> Console:
    global _con
    if _con is None or _con.closed:
        _con = Console()
        _con.connect()
    return _con


def reset_console() -> None:
    global _con
    if _con is not None:
        _con.close()
    _con = None


# ---------------------------------------------------------------------------
# Screen
# ---------------------------------------------------------------------------

def screenshot() -> str:
    os.makedirs(RUN, exist_ok=True)
    png = os.path.join(RUN, "screen.png")
    q = qmp()
    try:
        try:
            q.cmd("screendump", filename=png, format="png")
        except (RuntimeError, TypeError):
            ppm = os.path.join(RUN, "screen.ppm")
            q.hmp("screendump " + ppm)
            ppm_to_png(ppm, png)
    finally:
        q.close()
    return png


def ppm_to_png(src: str, dst: str) -> None:
    with open(src, "rb") as f:
        magic = f.readline().strip()
        if magic != b"P6":
            raise RuntimeError("unexpected screendump format %r" % magic)
        line = f.readline()
        while line.startswith(b"#"):
            line = f.readline()
        w, h = map(int, line.split())
        maxval = int(f.readline())
        if maxval != 255:
            raise RuntimeError("unsupported maxval %d" % maxval)
        raw = f.read()
    stride = w * 3
    rows = b"".join(b"\x00" + raw[y * stride:(y + 1) * stride] for y in range(h))

    def chunk(tag: bytes, data: bytes) -> bytes:
        return (struct.pack(">I", len(data)) + tag + data
                + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF))

    png = (b"\x89PNG\r\n\x1a\n"
           + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
           + chunk(b"IDAT", zlib.compress(rows, 6))
           + chunk(b"IEND", b""))
    with open(dst, "wb") as f:
        f.write(png)


# ---------------------------------------------------------------------------
# Keyboard
# ---------------------------------------------------------------------------

SHIFTED = {
    "!": "1", "@": "2", "#": "3", "$": "4", "%": "5", "^": "6", "&": "7",
    "*": "8", "(": "9", ")": "0", "_": "minus", "+": "equal",
    "{": "bracket_left", "}": "bracket_right", "|": "backslash",
    ":": "semicolon", '"': "apostrophe", "<": "comma", ">": "dot",
    "?": "slash", "~": "grave_accent",
}
PLAIN = {
    " ": "spc", "\t": "tab", "\n": "ret", "-": "minus", "=": "equal",
    "[": "bracket_left", "]": "bracket_right", "\\": "backslash",
    ";": "semicolon", "'": "apostrophe", "`": "grave_accent",
    ",": "comma", ".": "dot", "/": "slash",
}


def keys_for(text: str) -> list[str]:
    out = []
    for ch in text:
        if ch in SHIFTED:
            out.append("shift-" + SHIFTED[ch])
        elif ch in PLAIN:
            out.append(PLAIN[ch])
        elif ch.isascii() and ch.isupper():
            out.append("shift-" + ch.lower())
        elif ch.isascii() and ch.isalnum():
            out.append(ch)
        else:
            raise ValueError("cannot type character %r" % ch)
    return out


def send_keys(text: str, delay: float = 0.04) -> None:
    q = qmp()
    try:
        for k in keys_for(text):
            q.hmp("sendkey " + k)
            time.sleep(delay)
    finally:
        q.close()
    time.sleep(0.1)


# ---------------------------------------------------------------------------
# Pointer
# ---------------------------------------------------------------------------

# The guest mouse is driven by writing absolute events to /dev/mousein.  That
# file takes "A x y buttons [msec]" and calls absmousetrack() directly, so the
# pointer lands exactly where asked without touching the emulated PS/2 mouse.
BTN = {"left": 1, "middle": 2, "right": 4}


def _mouse(x: int, y: int, buttons: int) -> None:
    x = max(0, min(GUEST_W - 1, int(x)))
    y = max(0, min(GUEST_H - 1, int(y)))
    r = console().command("echo 'A %d %d %d' >/dev/mousein" % (x, y, buttons),
                          timeout=10)
    if not r["ok"]:
        raise RuntimeError("cannot inject mouse event: %s" % r.get("error"))


def move_to(x: int, y: int) -> None:
    _mouse(x, y, 0)


def click(x: int, y: int, button: str = "left", count: int = 1) -> None:
    if button not in BTN:
        raise ValueError("button must be left, middle or right")
    b = BTN[button]
    # Keep one open /dev/mousein channel for the press and release: the
    # driver tracks button state per open file, so two separate echo(1)s
    # would leave the button latched.
    seq = "echo 'A %d %d %d'; sleep 1; echo 'A %d %d 0'" % (x, y, b, x, y)
    for _ in range(count):
        r = console().command("{ %s } >/dev/mousein" % seq, timeout=15)
        if not r["ok"]:
            raise RuntimeError("cannot inject click: %s" % r.get("error"))


# ---------------------------------------------------------------------------
# Lifecycle
# ---------------------------------------------------------------------------

def _accel() -> list[str]:
    return ["-enable-kvm"] if os.access("/dev/kvm", os.R_OK | os.W_OK) else []


def start_vm(vnc: str = VNC_ADDR, memory: int = 1024) -> dict:
    if running():
        return {"running": True, "already": True, "pid": int(open(PIDFILE).read())}
    if not os.path.isfile(IMAGE):
        raise RuntimeError(
            "no image at %s; set NINEFRONT_IMAGE or place a 9front raw image there"
            % IMAGE)
    if shutil.which("qemu-system-x86_64") is None:
        raise RuntimeError("qemu-system-x86_64 not found")
    os.makedirs(RUN, exist_ok=True)
    for f in (QMP_PATH, SERIAL_PATH, PIDFILE):
        try:
            os.remove(f)
        except OSError:
            pass
    cmd = [
        "qemu-system-x86_64", *_accel(),
        "-m", str(memory), "-smp", "2",
        "-drive", "file=%s,format=raw" % IMAGE,
        "-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:%d-:17019" % HOSTFWD_PORT,
        "-device", "e1000,netdev=n0",
        "-vga", "std", "-vnc", vnc,
        "-serial", "unix:%s,server=on,wait=off" % SERIAL_PATH,
        "-qmp", "unix:%s,server=on,wait=off" % QMP_PATH,
        "-pidfile", PIDFILE,
        "-daemonize",
    ]
    subprocess.run(cmd, check=True)
    for _ in range(100):
        if os.path.exists(QMP_PATH) and os.path.exists(SERIAL_PATH):
            break
        time.sleep(0.1)
    reset_console()
    # Attach the serial chardev now, before the guest writes to COM1.  QEMU
    # only hands the first client the port; connecting lazily can miss it.
    console()
    return {"running": running(), "pid": int(open(PIDFILE).read()),
            "vnc": vnc, "serial": SERIAL_PATH}


def stop_vm() -> dict:
    reset_console()
    if not running():
        return {"running": False}
    pid = int(open(PIDFILE).read())
    try:
        os.kill(pid, 15)
    except OSError:
        pass
    for _ in range(40):
        if not running():
            break
        time.sleep(0.1)
    else:
        try:
            os.kill(pid, 9)
        except OSError:
            pass
    return {"running": running()}


def _probe(c: Console, timeout: float = 1.0) -> bool:
    """Is a shell answering on the serial port?"""
    c.drain()
    c.write("echo __probe__\n")
    ok, _ = c.expect(r"(?m)^__probe__\r?$", timeout)
    return ok


def _start_serial_shell(steps: list) -> None:
    """Boot to the VGA console, then attach an rc to COM1.

    The VGA console is only used here.  Once rc is reading /dev/eia0 the rest
    of the setup runs over serial, where it cannot be stolen by rio.
    """
    # The firmware, bootloader and login prompts are not visible on COM1, so
    # this is necessarily timed.  Extra newlines are harmless: the console's
    # input queue holds them until each prompt asks.
    time.sleep(7)
    send_keys("\n")
    steps.append({"vga": "accept bootargs"})
    time.sleep(10)
    send_keys("\n")
    steps.append({"vga": "accept user[glenda]"})
    time.sleep(8)
    # Respawn the shell if a syntax error exits it; otherwise one bad command
    # would take the automation channel down for the rest of the boot.
    send_keys("rc -c 'while(~ 1 1) rc </dev/eia0 >/dev/eia0 >[2=1]' &\n")
    steps.append({"vga": "start serial shell"})

    c = console()
    for attempt in range(12):
        if _probe(c):
            steps.append({"serial": "shell responds"})
            # Park the VGA shell.  It still owns fd 0 = /dev/cons, and if it
            # keeps reading, it competes with rio for the keyboard.  sleep(1)
            # execs in its place and never reads the console.
            time.sleep(0.3)
            send_keys("exec sleep 1000000000\n")
            steps.append({"vga": "park console shell"})
            return
        time.sleep(2)
        if attempt == 4:
            # The boot may have been slower than the timings above; the VGA
            # console is still at the login shell, so try once more.
            send_keys("rc -c 'while(~ 1 1) rc </dev/eia0 >/dev/eia0 >[2=1]' &\n")
            steps.append({"vga": "start serial shell (retry)"})
    raise RuntimeError("the serial shell did not answer; the VGA console may not have reached a prompt")


def _boot_serial(mode: str) -> dict:
    c = console()
    steps: list = []
    if not _probe(c):
        _start_serial_shell(steps)

    def run(cmd: str, timeout: float = 90) -> dict:
        r = c.command(cmd, timeout=timeout)
        steps.append({"cmd": cmd, "ok": r["ok"],
                      "status": r.get("status", ""),
                      "output": r["output"][-300:]})
        if not r["ok"]:
            raise RuntimeError("%s failed: %s\n%s" % (cmd, r.get("error"), r["output"]))
        return r

    run("ip/ipconfig", timeout=60)
    # screenrc's prompts only appear when its variables are set to "ask";
    # setting them directly picks the mode without any interaction.
    run("vgasize=%dx%dx16 monitor=vesa mouseport=ps2 screenrc" % (GUEST_W, GUEST_H), timeout=120)
    # The pointer is injected through /dev/mousein rather than the emulated
    # PS/2 mouse: QEMU's PS/2 events do not reach the driver reliably while
    # the VGA console owns the i8042, and absolute injection is exact anyway.
    if mode == "rio":
        # Rio owns the VGA console and its keyboard; its stdin is /dev/null so
        # the -i window exits immediately and never competes for COM1.
        run("rio -i rc </dev/null >/dev/null >[2=1] &", timeout=30)
        time.sleep(1.0)
        r = run("ls /srv/rio.* >[2]/dev/null", timeout=15)
        if not r["output"].strip():
            raise RuntimeError("rio did not post a /srv/rio.* file")
        # The serial shell must have survived rio's console takeover.
        if not _probe(c):
            raise RuntimeError("serial shell stopped answering after rio started")
        steps.append({"serial": "still alive after rio"})
    return {"mode": mode, "steps": steps, "screen": screenshot()}


def boot(mode: str = "rio") -> dict:
    if mode not in ("rio", "console"):
        raise ValueError("mode must be rio or console")
    return _boot_serial(mode)


# ---------------------------------------------------------------------------
# MCP tools
# ---------------------------------------------------------------------------

@mcp.tool()
def vm_status() -> dict:
    """Report whether the QEMU-hosted 9front VM is running, and how to reach it."""
    pid = None
    if os.path.exists(PIDFILE):
        try:
            pid = int(open(PIDFILE).read())
        except ValueError:
            pid = None
    return {
        "running": running(),
        "pid": pid,
        "image": IMAGE,
        "qmp": QMP_PATH if os.path.exists(QMP_PATH) else None,
        "serial": SERIAL_PATH if os.path.exists(SERIAL_PATH) else None,
        "vnc": VNC_ADDR,
        "run_dir": RUN,
    }


@mcp.tool()
def vm_start(boot_guest: bool = True, mode: str = "rio",
             vnc: str = VNC_ADDR, memory: int = 1024) -> dict:
    """Start the 9front VM and, by default, bring it up to rio or the console.

    mode="rio" gives the window system, which an agent can drive with
    vm_window/vm_click; mode="console" stops at a full-screen serial shell.
    """
    out = start_vm(vnc=vnc, memory=memory)
    if boot_guest and not out.get("already"):
        out["boot"] = boot(mode)
    return out


@mcp.tool()
def vm_stop() -> dict:
    """Power off the 9front VM."""
    return stop_vm()


@mcp.tool()
def vm_reboot(mode: str = "rio") -> dict:
    """Power cycle the VM and boot it again."""
    stop_vm()
    time.sleep(0.5)
    start_vm()
    return {"boot": boot(mode)}


@mcp.tool()
def vm_boot(mode: str = "rio") -> dict:
    """Drive a running VM through login, networking and the VGA setup."""
    return boot(mode)


@mcp.tool()
def vm_screen() -> Image:
    """Screenshot the guest display as a PNG."""
    return Image(path=screenshot(), format="png")


@mcp.tool()
def vm_console(cmd: str, timeout: int = 60) -> dict:
    """Run an rc command on the serial console and return its output and status.

    This is the reliable way to do things: it waits for the shell to finish
    instead of sleeping.  The VM is not in a rio window here, so /dev/wctl and
    /dev/winname are absent; use vm_window to work with the display.
    """
    return console().command(cmd, timeout=timeout)


@mcp.tool()
def vm_send(text: str) -> str:
    """Write raw text to the serial console without waiting for a reply."""
    console().write(text)
    return "sent %d bytes" % len(text)


@mcp.tool()
def vm_read(timeout: float = 1.0) -> str:
    """Drain console output produced since the last read."""
    time.sleep(max(0.0, timeout))
    return console().drain()


@mcp.tool()
def vm_window(cmd: str = "rc", rect: Optional[list[int]] = None) -> dict:
    """Open a rio window running cmd and make it the keyboard focus.

    rect is [minx, miny, maxx, maxy] in guest pixels; defaults to most of the
    1024x768 screen.  The window gets its own /dev/console, /dev/draw and
    /dev/winname, which is what a graphical client such as rcpu needs.

    Creation uses rio's window(1) helper, which gives the command a proper
    window console.  Focus is set by mounting the wsys for that window id and
    writing "current" to its wctl, so typing does not depend on a mouse click.
    """
    r = rect or [0, 0, GUEST_W - 24, GUEST_H - 40]
    if len(r) != 4:
        raise ValueError("rect must be [minx, miny, maxx, maxy]")
    c = console()
    got = c.command("ls /srv/rio.* >[2]/dev/null", timeout=15)
    if not got["ok"] or not got["output"].strip():
        raise RuntimeError("rio is not running; start it with vm_boot(mode='rio')")
    srv = got["output"].strip().splitlines()[-1].strip()

    out = c.command("wsys=%s window -r %d %d %d %d %s"
                    % (srv, r[0], r[1], r[2], r[3], cmd), timeout=30)
    time.sleep(0.5)

    # Window ids are listed by the wsys directory; the new one is the largest.
    ids_out = c.command(
        "unmount /mnt/wg >[2]/dev/null; mkdir -p /mnt/wg;"
        " mount %s /mnt/wg none; ls /mnt/wg/wsys" % srv, timeout=15)
    ids = []
    for word in ids_out["output"].split():
        tail = word.rstrip("/").split("/")[-1]
        if tail.isdigit():
            ids.append(int(tail))
    if not ids:
        raise RuntimeError("window was created but no window id was listed: %s"
                           % ids_out["output"])
    wid = max(ids)

    mp = "/mnt/w%d" % wid
    c.command("unmount %s >[2]/dev/null; mkdir -p %s;"
              " mount %s %s %d; echo current > %s/wctl"
              % (mp, mp, srv, mp, wid, mp), timeout=20)

    time.sleep(0.3)
    return {"srv": srv, "id": wid, "mount": mp, "ok": out["ok"],
            "output": out["output"], "status": out.get("status", ""),
            "screen": screenshot()}


@mcp.tool()
def vm_type(text: str, enter: bool = False) -> str:
    """Type text into the focused rio window (see vm_window)."""
    send_keys(text + ("\n" if enter else ""))
    return "typed %d characters" % len(text)


@mcp.tool()
def vm_key(keys: str) -> str:
    """Press a key or chord, e.g. "ret", "esc", "ctrl-c", "shift-3", "alt-tab"."""
    q = qmp()
    try:
        q.hmp("sendkey " + keys)
    finally:
        q.close()
    return "sent " + keys


@mcp.tool()
def vm_click(x: int, y: int, button: str = "left", count: int = 1) -> str:
    """Click at absolute guest coordinates.

    Rio's own menu is easier to drive with wctl commands (vm_window does this);
    this is for the pointer inside a window.
    """
    click(x, y, button, count)
    return "clicked %s at %d,%d" % (button, x, y)


@mcp.tool()
def vm_move(x: int, y: int) -> str:
    """Move the emulated pointer to absolute guest coordinates."""
    move_to(x, y)
    return "moved to %d,%d" % (x, y)


@mcp.tool()
def vm_drag(x1: int, y1: int, x2: int, y2: int, button: str = "left") -> str:
    """Drag from one absolute guest coordinate to another."""
    if button not in BTN:
        raise ValueError("button must be left, middle or right")
    b = BTN[button]
    steps = 8
    parts = ["echo 'A %d %d %d'" % (x1, y1, b)]
    for i in range(1, steps + 1):
        parts.append("echo 'A %d %d %d'"
                     % (x1 + (x2 - x1) * i // steps,
                        y1 + (y2 - y1) * i // steps, b))
    parts.append("echo 'A %d %d 0'" % (x2, y2))
    r = console().command("{ %s } >/dev/mousein" % "; ".join(parts), timeout=20)
    if not r["ok"]:
        raise RuntimeError("cannot inject drag: %s" % r.get("error"))
    return "dragged to %d,%d" % (x2, y2)


if __name__ == "__main__":
    mcp.run()
