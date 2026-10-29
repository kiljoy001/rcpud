# p9wl reference: the C compositor and the real-client recording

This directory keeps the parts of the p9wl test work that are not the Go port
in `pkg/p9wl/`.  The port was validated against the real C compositor, not just
against synthetic golden vectors; these files are how that was done and how to
do it again.

## Provenance

Upstream: <https://github.com/maksym-radziwill/p9wl>

Commit used: `05e94ac6099cf9a8fc807ac86b64f6ce2acd8285`

The upstream tree is **not vendored** here because it has no license file, so
redistributing it would be questionable.  `p9wl-test-hook.patch` plus the
pinned commit are enough to reproduce the exact working tree:

```sh
util/p9wl-ref/build.sh                 # clones into util/p9wl-ref/build
# or, with the private wlroots prefix used for the test:
WLROOTS_PREFIX=/tmp/opencode/wl-0.19 util/p9wl-ref/build.sh
```

The working clone from the original session is at `/tmp/opencode/p9wl-test`
(and the unpatched one at `/tmp/opencode/p9wl-src`); both are scratch and may
disappear on reboot.

## The test hook

p9wl's normal draw path allocates a **new** devdraw client with
`/dev/draw/new`.  On a real rio that creates a window; drawterm's devdraw
allocates a client but never creates a GUI window, so nothing appears.  To
exercise the draw protocol without a display, the hook lets p9wl draw into an
**existing** client:

```
P9WL_CLIENT=<id>   use this devdraw client id instead of /dev/draw/new
P9WL_W=<width>     client width  (default 768)
P9WL_H=<height>    client height (default 576)
```

`p9wl-test-hook.patch` is the `draw/draw.c` diff.  It only changes
`init_draw()`; the rest of the compositor is untouched.

## Reproducing the recording

`fakedraw` is a small 9P server providing just the files p9wl needs
(`draw/new`, `draw/1/data`, `draw/1/ctl`, `wctl`) and recording everything
written to `draw/1/data`.  `util/wlpattern` is the Wayland client: a 320x240
window with a red/blue field, a green square, and a text-like stripe.

```sh
# terminal 1: the fake devdraw
go run ./util/p9wl-ref/fakedraw -addr 127.0.0.1:5640 -out draw.bin -w 320 -h 240

# terminal 2: p9wl drawing into that client
P9WL_CLIENT=1 P9WL_W=320 P9WL_H=240 \
  LD_LIBRARY_PATH=/tmp/opencode/wl-0.19/lib/x86_64-linux-gnu:/tmp/opencode/wl-0.19/lib \
  ./util/p9wl-ref/build/p9wl -h 127.0.0.1:5640

# terminal 3: the real Wayland client
WAYLAND_DISPLAY=wayland-1 ./wlpattern
```

The checked-in result is `pkg/p9wl/testdata/wlpattern.draw` (28,320 bytes).
`pkg/p9wl/wlpattern_test.go` replays it through `p9wl.Device` and compares the
screen with `wlpattern.c`'s `fill()`, allowing for the small border offset
between the window and the devdraw screen.

`drawdump` is the standalone version of that replay; it writes a PPM:

```sh
go run ./util/p9wl-ref/drawdump -in pkg/p9wl/testdata/wlpattern.draw -out screen.ppm
```

## Build environment used

- wlroots 0.19.3
- pixman 0.44.2
- fftw 3.3.10 (single precision, `-lfftw3f`)
- wayland-server and xkbcommon from the distribution

The private prefix from the session was `/tmp/opencode/wl-0.19` with
`lib/x86_64-linux-gnu/pkgconfig`.  `build.sh` sets `PKG_CONFIG_PATH` and
`LD_LIBRARY_PATH` from `WLROOTS_PREFIX` when given.
