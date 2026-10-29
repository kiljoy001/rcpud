#!/bin/sh
# Build the reference p9wl compositor with the test hook applied.
#
#   util/p9wl-ref/build.sh [destination]
#
# Needs gcc, make, pkg-config, wayland-server, xkbcommon, and wlroots 0.19
# (plus pixman and fftw3f).  If wlroots lives in a private prefix:
#
#   WLROOTS_PREFIX=/tmp/opencode/wl-0.19 util/p9wl-ref/build.sh
#
# The default destination is util/p9wl-ref/build; it is not checked in.

set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
dest=${1:-"$here/build"}
ref=05e94ac6099cf9a8fc807ac86b64f6ce2acd8285

if [ ! -d "$dest/.git" ]; then
	git clone https://github.com/maksym-radziwill/p9wl "$dest"
fi

git -C "$dest" checkout "$ref"

if git -C "$dest" apply --check "$here/p9wl-test-hook.patch" 2>/dev/null; then
	git -C "$dest" apply "$here/p9wl-test-hook.patch"
	echo "applied p9wl-test-hook.patch"
else
	echo "p9wl-test-hook.patch already applied; continuing" >&2
fi

if [ -n "${WLROOTS_PREFIX:-}" ]; then
	PKG_CONFIG_PATH="$WLROOTS_PREFIX/lib/x86_64-linux-gnu/pkgconfig:$WLROOTS_PREFIX/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
	LD_LIBRARY_PATH="$WLROOTS_PREFIX/lib/x86_64-linux-gnu:$WLROOTS_PREFIX/lib:${LD_LIBRARY_PATH:-}"
	export PKG_CONFIG_PATH LD_LIBRARY_PATH
fi

make -C "$dest"
echo "built $dest/p9wl"
