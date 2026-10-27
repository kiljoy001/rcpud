# rcpud — Remote CPU Daemon

Run a Linux shell from 9front with standard `rcpu`, and route Plan 9 binaries
back home so they run on the machine that can actually run them.

rcpud speaks drawterm's cpu protocol — dp9ik authentication through factotum,
TLS-PSK transport, `exportfs` namespace export, and an rc shell with job
control. Nothing needs to change on the 9front side to get a shell.

On top of that it adds **smart execution**: a Plan 9 a.out binary found in the
Linux filesystem is staged into the client's namespace and executed by the
9front client through a small service called [`execfs`](execfs/execfs.c), with
stdin, stdout and windows staying in the same session.

## Quick Start

### 1. Prerequisites

- **plan9port** — `factotum`, `9p`, `9pfuse`, `rc`, `9c`/`9l` for `execfs`.
- **OpenSSL development headers** — for the TLS-PSK CGo wrapper.
- **Go 1.21+**.
- **FUSE** — `9pfuse` mounts the session namespace for the shell.

### 2. Build

```sh
make rcpud     # bin/rcpud
make execfs    # bin/execfs (portable build; see execfs/ for the 9front build)
```

### 3. Authentication

rcpud authenticates with `factotum`. It looks in `$NAMESPACE`:

```sh
export NAMESPACE=/tmp/ns.$USER
mkdir -p $NAMESPACE
factotum &

echo 'key proto=dp9ik dom=rentonsoftworks.coin user=scott !password=secret' \
  | 9p write factotum/ctl
```

### 4. Run

```sh
./bin/rcpud -l :17019
```

From a 9front terminal:

```sh
rcpu -h <linux_ip> -u <user>
```

The session starts plan9port's `rc` (from `$PLAN9/bin/rc`, default
`/usr/local/plan9/bin/rc`) with the 9front namespace mounted at `$NAMESPACE`.

Add a display to the same session with one flag:

```sh
./bin/rcpud -l :17019 -graphics -graphics-cmd foot
```

That needs a `p9wl` binary on `PATH` (or `-p9wl <path>`). See
[Display](#display-one-session-not-two).

## Smart execution

Run a Plan 9 binary from the Linux shell and it executes on 9front:

```sh
# on 9front, once per login
execfs &
```

```sh
# on Linux, once, as root
./util/install-binfmt /usr/local/bin/rcpud
```

Now, in an rcpu session:

```sh
$ ./hello.6            # a 6.out, mounted from 9front or copied to Linux
$ acme                # Plan 9 editor, drawn natively by 9front
```

### How it works

```
Linux shell                 rcpud daemon                     9front client
    |                           |                                 |
    +-- execve hello.6 -------->|                                 |
        (binfmt_misc)           |                                 |
    rcpud -dispatch             |                                 |
        | open srv/exec/clone   |                                 |
        +---------------------->| stage hello.6 -> /tmp/.p9exec/  |
                                | <sha256>  (content-addressed)   |
                                | open client's srv/exec/clone -->|
                                | write "path\0argv0\0args\n" --->| execfs
                                |                                 |   fork/exec
                                | read "exit 0\n" <---------------|
        | exit 0 <--------------|                                 |
```

- **The clone file is the protocol.** Every `open("/srv/exec/clone")` is one
  execution, so there is no request ID and no shared "last exec" state.
  Concurrent dispatches cannot collide.
- **Staging, not path translation.** The daemon copies the executable into the
  client's namespace (`/tmp/.p9exec/<sha256>`) and asks the client to exec that
  path. Plan 9 can exec from a 9P mount, and the file is visible to the client
  by construction.
- **Line-terminated requests** so a 9P write split across messages is harmless.
- **Status is text**: `exit N`, `signal name`, or `fail reason`.

`execfs` is a normal 9front file server, not a patch to anything. It inherits
the user's namespace, so a routed program shares `/dev/cons`, `/dev/draw` and
the clipboard with the rest of the session. A Plan 9 GUI program routed this
way draws natively on 9front: no pixels cross the network.

### Building execfs on 9front

```sh
cd execfs
6c execfs.c && 6l -o execfs execfs.6
cp execfs /bin/execfs
echo 'execfs &' >> /lib/profile
```

`make execfs` builds a portable copy with plan9port, used by the Linux tests.

### Limitations

- execfs children inherit execfs's namespace, which is the user's login
  namespace. It assumes the session's console is that namespace's `/dev/cons`
  (true under drawterm). Multiple concurrent sessions need an explicit `cons=`
  in the request, which is not implemented.
- Arguments may not contain newlines.
- Only regular files are staged, up to 64 MiB.
- Registration uses the `P` flag, so `argv[0]` is preserved. Both documented
  argument orders are accepted.

## Flags

| Flag | Description | Default |
|------|-------------|---------|
| `-l <addr>` | Listen address (e.g. `:17019`). Empty means stdio. | `""` |
| `-mount <path>` | Serve a local directory at `/<name>`. `path` or `name=path`, repeatable. | none |
| `-no-strip` | Do not strip ANSI escape sequences from the shell stream. | `false` |
| `-drawsrv <addr>` | Enable local `/dev/fb/data` export (see below). | `""` |
| `-graphics` | Serve the session namespace to a local p9wl compositor. | `false` |
| `-graphics-cmd <cmd>` | Program to run inside the compositor (e.g. `foot`). | none |
| `-p9wl <path>` | Path to the p9wl binary. | `p9wl` |
| `-dispatch` | binfmt_misc handler mode. Not for direct use. | `false` |

Mounts appear at the namespace root as `/scott`, `/work`, and so on, alongside
the client's own tree.

## Namespace

| Path | Meaning |
|------|---------|
| `/dev/cons` | the client's console, proxied |
| `/srv/exec/clone` | remote execution (smart execution) |
| `/log` | live daemon log |
| `/<mount>` | local directories from `-mount` |
| `/plan9`, `/bin` | plan9port, auto-mounted if installed |

## Status

| Feature | Status |
|---------|--------|
| dp9ik authentication via factotum | done |
| TLS-PSK channel | done |
| Interactive rc shell with pty job control | done |
| `/dev/cons` proxied from the client | done |
| `-mount` local directories | done |
| Smart execution (`/srv/exec/clone` + execfs) | done |
| binfmt_misc registration | `bin/install-binfmt` |
| ANSI escape stripping | done |
| Terminal resize | not yet (pty fixed at 24×80) |
| Framebuffer desktop forwarding | separate project, see below |
| systemd unit | not yet |

### Display: one session, not two

`-graphics` makes the display ride on the session that is already open:

```
9front                                    Linux
  exportfs -r /dev                        rcpud -graphics -graphics-cmd foot
        ▲                                   ├─ shell (rcpu, TLS-PSK)
        │                                   ├─ session namespace (go9p)
        └───────── one TLS-PSK 9P ──────────┤     ├─ /draw, /kbd, /mouse, /snarf
                                              │     │    (proxied from /dev)
                                              │     └─ /srv/exec/clone
                                              └─ p9wl ── plain 9P ──┘
                                                    (loopback)
```

The compositor is still p9wl, because its Wayland side is wlroots. What it no
longer does is open its own connection: rcpud proxies the client's `/dev/draw`
(and `kbd`, `mouse`, `snarf`, `wctl`, `winname`) into the session namespace and
serves that on loopback, so the compositor attaches to the *same*
authenticated namespace as the shell. No second login, no second export, no
certificate to copy.

The loopback listener is unauthenticated by design — any local process can
attach while the session lives. It is a per-user trust boundary, but worth
knowing.

`TestGraphicsProxyCarriesRealP9WL` runs the real p9wl binary through the proxy
against a fake 9front and decodes the result: it is the test that keeps the two
halves honest about the protocol.

### The display codec

`pkg/p9wl` is a Go port of the portable half of
[p9wl](https://github.com/maksym-radziwill/p9wl): the Plan 9 compressed image
codec, adaptive tile and alpha-delta encoding, the `/dev/draw` command
protocol, FFT phase-correlation scroll detection, and iounit-bounded batching.
It is a normal importable package, not tied to this daemon:

```go
import "github.com/kiljoy001/rcpud/pkg/p9wl"

screen, _ := p9wl.NewScreen(sink, 1024, 672, imageID, deltaID, 32*1024)
for frame := range frames {
	st, err := screen.Present(frame)   // only changed tiles are sent
	...
}
```

`pkg/p9wl` also ships a reference `Device`, an in-memory `/dev/draw` that
applies a command stream, so the whole path can be exercised without 9front.
`go doc github.com/kiljoy001/rcpud/pkg/p9wl` has runnable examples.

`p9encode` is the smallest consumer: raw RGBA in, draw command stream out,
and `-decode` back again.

```sh
ffmpeg -i in.mp4 -vf scale=1024:672 -pix_fmt rgba -f rawvideo - \
  | ./bin/p9encode -size 1024x672 > stream
```

The Go encoder is byte-identical to the reference implementation, checked by
golden vectors generated from p9wl's `draw/compress.c`
(`pkg/p9wl/testdata/gen_golden.c`). Scroll detection recovers synthetic
translations exactly and runs in about 7 ms for a 256×256 region on this
machine, inside the paper's 5–10 ms budget.

What is *not* ported is the compositor: p9wl's Wayland half is wlroots, and
reimplementing it would be the moving-target problem the paper argues against.
A frame source is still needed — p9wl itself, a screen capture, or anything
that can produce RGBA frames — and the session does not yet expose a draw sink.
See `pkg/p9wl/doc.go`.

`drawsrv` (wsysmsg desktop forwarding) is a separate project. `-drawsrv` in
this tree only enables the local `/dev/fb/data` 9P file over DRM or `/dev/fb0`;
it does not connect to drawsrv.

## Testing against 9front

`util/9front-vm.sh` boots a 9front VM and brings it to a rio desktop, which is
the display end of the rcpu session (p9wl needs a rio window to take over;
drawterm does not provide one).

```sh
./util/9front-vm.sh            # QEMU window on $DISPLAY
./util/9front-vm.sh --vnc      # then: remmina -c vnc://127.0.0.1:5902
```

The image defaults to `~/VMs/9front.raw`. Inside the VM, log in as `glenda`
and, with rcpud running on the host:

```sh
rcpu -h 10.0.2.2 -u scott
```

The host is always `10.0.2.2` from the guest (QEMU user networking). The script
drives the console for you because 9front needs `aux/realemu` running before
`aux/vga` can program a VESA mode; without that, `#i` has no framebuffer and
rio fails.

### Driving the VM from an agent

`util/9front-mcp/` is an MCP server around the same image. It gives an agent a
text console on COM1 and control of rio windows, so the display side can be
exercised without a mouse: windows are created with rio's `window(1)` helper
and focused by writing `current` to their `wctl`.

The VM's real console stays on VGA (rio needs it), and COM1 carries a second,
independent shell. The pointer is injected through `/dev/mousein` with
absolute coordinates. No change to `plan9.ini` or the guest is required.

```sh
cd util/9front-mcp
python3 -m unittest -v test_server.py     # pure parts, no VM
python3 test_client.py 'echo hello'       # smoke test against the VM
```

Register it in `~/.config/opencode/opencode.json`:

```json
"mcp": {
  "9front-vm": {
    "type": "local",
    "command": ["/usr/bin/python3",
                "/home/scott/Repo/rcpud/util/9front-mcp/server.py"],
    "enabled": true
  }
}
```

See `util/9front-mcp/README.md` for the tool list, environment variables, and
the reason the serial port is not the kernel console.

## Tests

```sh
make test          # builds execfs, then: go test -tags rcpud ./cmd/rcpud ./internal/...
go test -tags rcpud -race ./cmd/rcpud/
```

Coverage is concentrated on the protocol edges:

- `execfs_test.go` — the real `execfs` binary over a 9P socket: exit status,
  arguments, missing binaries, eight concurrent executions.
- `exec_router_test.go` — staging into a client namespace, content addressing,
  request encoding, status parsing.
- `dispatch_test.go` — the real `-dispatch` handler against a real FUSE mount of
  the session namespace, plus the ELF/Plan 9/unknown routing decisions.
- `rcpud_test.go` — auth, script parsing, pty/direct shell, mounts, notes.

## Architecture

```
9front drawterm
    |
    +-- rcpu ----> rcpud:17019 --> p9any/dp9ik --> TLS-PSK
                                     |
                                     +--> read rc script (dir=, cmd=)
                                     +--> 9P client of the client's exportfs
                                     +--> session namespace (go9p) --> 9pfuse
                                     |      +-- /dev/cons proxy
                                     |      +-- /srv/exec/clone
                                     |      +-- /log, -mount trees
                                     +--> plan9port rc on a pty
```

Smart execution adds a second 9P hop in the other direction: the session's
`/srv/exec/clone` forwards to `execfs` in the client's own namespace, which
forks and reports a status.

## Project layout

```
cmd/rcpud/main.go        session setup, rcpu protocol, shell wiring
cmd/rcpud/authproxy.go   factotum RPC proxy (exact phase reads)
cmd/rcpud/ssl_psk.go     OpenSSL TLS-PSK wrapper (CGo)
cmd/rcpud/exec_router.go staging and the client-side clone protocol
cmd/rcpud/exec.go        /srv/exec/clone as seen by the dispatcher
cmd/rcpud/magic.go       a.out and ELF identification
cmd/rcpud/mount.go       9P view of local directories
cmd/rcpud/log.go         live /log over 9P
cmd/rcpud/fb.go          /dev/fb/data over 9P
pkg/p9wl/                portable Plan 9 draw codec and pipeline (importable)
cmd/p9encode/            raw frames to a /dev/draw command stream and back
execfs/execfs.c          the 9front-side exec service
util/install-binfmt      binfmt_misc registration
```

## Similar projects

[perpen/lx](https://github.com/perpen/lx) pioneered Linux as a Plan 9 cpu
server, in C against plan9port. rcpud takes the same idea in Go with drawterm
wire compatibility, and adds execution routing in the other direction.

## License

MIT
