# 9front VM MCP server

An MCP server that boots, observes, and drives the 9front QEMU VM in
`~/VMs/9front.raw`.  It exists so an agent can use rio without a mouse: the
server can open windows, focus them, type, and read the screen.

It is plain Python plus the MCP SDK and `qemu-system-x86_64`; nothing inside
9front is patched or added to the disk image.

## How it works

Two channels are used for different jobs:

```
VGA console   rio's console.  Driven with QEMU sendkey for the one command
              that starts everything else; after that rio owns it.

COM1          a second, independent rc shell.  The guest runs

                  rc -c 'while(~ 1 1) rc </dev/eia0 >/dev/eia0 >[2=1]'

              here, and every automation command goes over this channel.
```

Making COM1 the kernel console (`console=0` in `plan9.ini`) does **not** work
for this: rio reads its keyboard from `/dev/kbd`, and with `console=0` the
serial bytes arrive in that same queue, so rio steals the automation shell's
input.  Leaving VGA as the console avoids the conflict: rio gets the VGA
keyboard, while COM1 stays a plain character device.

The pointer is injected by writing absolute events to the guest's
`/dev/mousein`:

```
echo 'A 300 100 1'   # left button down at (300,100)
```

That is exact and avoids the emulated PS/2 mouse, which does not report
movement reliably while the VGA console owns the i8042.  Window focus does not
use the mouse at all: rio's per-window `wctl` has a `current` command, and the
server mounts the window's wsys and writes `current` there.

## Requirements

- `qemu-system-x86_64` on `PATH`
- `/dev/kvm` (falls back to TCG if not writable)
- the `mcp` Python package
- a 9front raw image, by default `~/VMs/9front.raw`

Environment overrides:

| variable | default | meaning |
| --- | --- | --- |
| `NINEFRONT_IMAGE` | `~/VMs/9front.raw` | disk image |
| `NINEFRONT_RUN` | `/tmp/9front-vm.$USER` | sockets, pid, screenshots |
| `NINEFRONT_VNC` | `127.0.0.1:2` | VNC display (port 5902) |
| `NINEFRONT_HOSTFWD_PORT` | `17109` | host port forwarded to guest 17019 |

## Tools

| tool | purpose |
| --- | --- |
| `vm_status` | running?, pid, image, sockets, VNC address |
| `vm_start(mode)` | start QEMU and boot; `mode` is `rio` or `console` |
| `vm_stop` | power off |
| `vm_reboot(mode)` | power cycle and boot |
| `vm_boot(mode)` | re-run login, networking, `screenrc`, and rio |
| `vm_screen` | PNG screenshot of the guest display |
| `vm_console(cmd)` | run an rc command over COM1, return output |
| `vm_send(text)` / `vm_read(timeout)` | raw serial write / drain |
| `vm_window(cmd)` | create a rio window, run `cmd`, focus it |
| `vm_type(text, enter)` | type into the focused window |
| `vm_key(keys)` | `ret`, `esc`, `ctrl-c`, `shift-3`, ... |
| `vm_move` / `vm_click` / `vm_drag` | absolute pointer via `/dev/mousein` |

`vm_window` uses rio's `window(1)` helper, finds the new window id in
`<wsys>/wsys`, mounts that id, and writes `current` to its `wctl`.  The mount
is returned as `mount`; it is a handle to that window for the life of the
shell.

## Example

```python
vm_start(mode="rio")
w = vm_window(cmd="rc")          # 1000x728 window, focused
vm_type("echo hello", enter=True)
vm_screen()                       # shows: hello
```

To run a graphical client in the window:

```python
w = vm_window(cmd="rcpu -h 10.0.2.2 -u scott")
```

The window has its own `/dev/console`, `/dev/draw`, and `/dev/winname`, which
is what a draw client such as rcpu needs.

## Known limits

- The boot phase (bootargs, user prompt) is timed, because those prompts are
  only on VGA before COM1 is available.  It has been reliable across many
  boots; `_start_serial_shell` retries the shell command once.
- A command that blocks for ever on COM1 (for example `cat` of a rio window's
  `text`, or `cat /mnt/wg/wsys`) will wedge the automation shell.  Use
  `vm_screen` to read windows; reboot to recover a wedged shell.
- `vm_click` injects button events for in-window use.  Rio's own menu and
  window focus are better driven by wctl (`vm_window`), because rio coalesces
  fast injected button pairs.

## Tests

`test_server.py` covers the pure parts (key mapping, console output cleaning,
PPM-to-PNG) without starting a VM:

```sh
cd util/9front-mcp
python3 -m unittest -v test_server.py
```
