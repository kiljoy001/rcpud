# rcpud — Remote CPU Daemon

Connect to Linux machines from 9front using standard `rcpu`.

rcpud is a 9P-native remote shell daemon. It speaks drawterm's cpu protocol — dp9ik authentication via factotum, TLS-PSK encrypted transport, exportfs namespace export, and shell sessions with job control. No changes needed on the 9front side. Run `rcpu -h <host>` and it works.

## Quick Start

### 1. Prerequisites

- **plan9port**: Provides `factotum`, `9p`, `9pfuse`, and `rc`.
- **OpenSSL Development Headers**: Required for the TLS-PSK CGo wrapper.
- **Go 1.21+**: For building the daemon.
- **FUSE**: Required for `9pfuse` to mount the remote namespace locally.

### 2. Build

```sh
make rcpud
```

This builds the binary to `bin/rcpud`.

### 3. Setup Authentication (Factotum)

`rcpud` uses `factotum` for `dp9ik` authentication. It looks for factotum in the directory specified by the `NAMESPACE` environment variable.

```sh
# Set a shared namespace for factotum and rcpud
export NAMESPACE=/tmp/ns.$USER
mkdir -p $NAMESPACE

# Start factotum
factotum &

# Add a dp9ik key for your user.
# The 'dom' (domain) must match what rcpud expects (default: rentonsoftworks.coin).
echo 'key proto=dp9ik dom=rentonsoftworks.coin user=scott !password=secret' \
  | 9p write factotum/ctl
```

### 4. Run the Daemon

```sh
# Listen on the standard rcpu port (17019)
./bin/rcpud -l :17019
```

### 5. Connect from 9front

From a 9front terminal:

```sh
rcpu -h <linux_ip> -u <user>
```

---

## Usage & Flags

```sh
rcpud [flags]
```

| Flag | Description | Default |
|------|-------------|---------|
| `-l <addr>` | Listen address (e.g. `:17019`). If empty, runs over stdio (for `inetd`/`ssh`). | `""` |
| `-mount <path>` | Export a local directory to the 9front client. Can be `path` or `name=path`. Repeatable. | `[]` |
| `-drawsrv <addr>` | Address of a running `drawsrv` instance (e.g. `:17029`) to enable framebuffer export. | `""` |
| `-no-strip` | Disable stripping of ANSI escape codes. | `false` |

### Example with Mounts

To mount your Linux home directory and a project folder:

```sh
./bin/rcpud -l :17019 -mount $HOME -mount work=/home/scott/projects/myproj
```

On 9front, these will appear under `/n/client/` (e.g., `/n/client/scott` and `/n/client/work`).

## Features

| Feature | Status |
|---------|--------|
| dp9ik authentication via factotum | Done |
| TLS-PSK encrypted channel | Done |
| Interactive rc shell with pty job control | Done |
| Delete key (note relay → SIGINT) | Done |
| `/dev/cons` proxied from drawterm | Done |
| ANSI escape stripping for clean output | Done |
| `-mount` flag: serve local directories | Done |
| Hostname display in shell prompt | Done |
| systemd service file | TBD |

## drawsrv — graphical desktop forwarding

[drawsrv](https://github.com/kiljoy001/drawsrv) is a separate daemon that forwards
the Linux framebuffer to 9front via the wsysmsg draw protocol. It integrates with
rcpud via the `-drawsrv` flag:

```sh
rcpud -l :17019 -drawsrv :17029
```

See the [drawsrv repo](https://github.com/kiljoy001/drawsrv) for details.

## Architecture

```
9front drawterm
    │
    └── rcpu ──→ rcpud:17019 ──→ dp9ik auth ──→ TLS-PSK ──→ shell + namespace
```

For graphical sessions, drawsrv runs alongside rcpud:

```
9front drawterm
    │
    ├── rcpu ──→ rcpud:17019 ──→ shell
    │
    └── rcpu -G ──→ drawsrv:17029 ──→ fb capture ──→ wsysmsg
                                          │
                               uinput mouse/kbd ←──┘
```

## Project Structure

```
cmd/rcpud/main.go      — CPU daemon entry point: auth, TLS, pty shell, namespace serving
cmd/rcpud/authproxy.go — Fixed factotum proxy (io.ReadFull TCP bugfix)
cmd/rcpud/ssl_psk.go   — OpenSSL TLS-PSK wrapper (CGo)
cmd/rcpud/mount.go     — Local directory serving through 9P namespace
cmd/rcpud/gortns.go    — Agent manager (experimental)
```

## Similar projects

[perpen/lx](https://github.com/perpen/lx) pioneered the idea of using Linux as a Plan 9 cpu server. Written in C against plan9port, last updated 2019. rcpud takes the same idea in Go with drawterm wire compatibility.

## License

MIT
