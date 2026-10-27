#!/bin/sh
# 9front-vm.sh - boot a 9front test VM and bring it up to a usable rio desktop.
#
# The VM is the non-Linux end of an rcpu session: it runs rcpu to rcpud, exports
# its /dev/draw, and shows what p9wl sends. Getting a framebuffer out of 9front
# under QEMU needs two manual steps (real-mode emulator, then aux/vga), so this
# script drives the console for you.
#
# Usage:
#   util/9front-vm.sh              # GTK window on $DISPLAY
#   util/9front-vm.sh --vnc        # VNC on 127.0.0.1:5902, no window
#   util/9front-vm.sh --console    # keyboard-only: stop at the console, no rio
#   util/9front-vm.sh --image F    # use another disk image
#   IMAGE=... VNC=127.0.0.1:5 util/9front-vm.sh --vnc
#
# Inside the VM, log in as glenda (no password). The script leaves you at a rio
# desktop with a console window; type `rcpu -h 10.0.2.2 -u scott` there once the
# host is running rcpud.
#
# The host is always 10.0.2.2 from inside the guest (QEMU user networking).

set -eu

IMAGE=${IMAGE:-$HOME/VMs/9front.raw}
VNC=${VNC:-127.0.0.1:2}
MODE=gtk
RIO=1

while [ $# -gt 0 ]; do
	case $1 in
	--vnc) MODE=vnc ;;
	--gtk) MODE=gtk ;;
	--console) RIO=0 ;;
	--image) shift; IMAGE=$1 ;;
	-h|--help) sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	*) echo "9front-vm: unknown option $1" >&2; exit 2 ;;
	esac
	shift
done

if [ ! -f "$IMAGE" ]; then
	echo "9front-vm: no image at $IMAGE" >&2
	echo "Get one with:" >&2
	echo "  curl -LO https://iso.only9fans.com/release/9front-11554.amd64.qcow2.gz" >&2
	echo "  gunzip -c 9front-11554.amd64.qcow2.gz | qemu-img convert -O raw - $IMAGE" >&2
	exit 1
fi

RUN=${RUN:-/tmp/9front-vm.$USER}
rm -rf "$RUN"
mkdir -p "$RUN"

ACCEL=
if [ -w /dev/kvm ]; then
	ACCEL="-enable-kvm"
else
	echo "9front-vm: /dev/kvm not available, falling back to TCG (slow)" >&2
fi

case $MODE in
gtk)
	if [ -z "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
		echo "9front-vm: no DISPLAY; use --vnc instead" >&2
		exit 1
	fi
	DISPLAYARG="-display gtk,zoom-to-fit=on"
	;;
vnc)
	DISPLAYARG="-vnc $VNC"
	port=$((5900 + ${VNC##*:}))
	;;
esac

qemu-system-x86_64 $ACCEL -m 1024 -smp 2 \
	-drive "file=$IMAGE,format=raw" \
	-netdev user,id=n0 -device e1000,netdev=n0 \
	-vga std $DISPLAYARG \
	-monitor "unix:$RUN/mon.sock,server=on,wait=off" \
	-pidfile "$RUN/pid" \
	-daemonize

cleanup() {
	if [ -f "$RUN/pid" ]; then
		kill "$(cat "$RUN/pid")" 2>/dev/null || true
	fi
}
trap 'cleanup; exit 0' INT TERM
trap cleanup EXIT

# Drive the guest console: accept the boot arguments, log in, initialise the
# framebuffer, and start rio.
python3 - "$RUN/mon.sock" "$RIO" <<'PY'
import socket, sys, time

sock = sys.argv[1]
want_rio = sys.argv[2] == "1"

def connect():
    for _ in range(50):
        try:
            s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            s.connect(sock)
            return s
        except OSError:
            time.sleep(0.1)
    sys.exit("9front-vm: monitor socket never appeared")

s = connect()

def key(k, d=0.06):
    s.sendall(("sendkey %s\n" % k).encode())
    time.sleep(d)

def type_text(t):
    km = {' ': 'spc', '/': 'slash', '-': 'minus', '.': 'dot',
          '&': 'shift-7', ':': 'shift-semicolon', '_': 'shift-minus'}
    for c in t:
        key(km.get(c, c))

time.sleep(6)
key('ret')                      # accept bootargs
time.sleep(10)
type_text('glenda'); key('ret') # no password set
time.sleep(8)
type_text('ip/ipconfig'); key('ret'); time.sleep(2)
# 9front needs the real-mode emulator before aux/vga can program the VESA mode
type_text('aux/realemu &'); key('ret'); time.sleep(1)
type_text('aux/vga -l 1024x768x16'); key('ret'); time.sleep(3)
# aux/vga programs the mode but does not publish the draw device. screenrc
# does the bind (and it needs no quoted arguments, which the monitor's
# sendkey cannot type reliably).
type_text('screenrc'); key('ret'); time.sleep(2)
key('ret')                      # accept screenrc's defaults if it asks
time.sleep(1)
if RIO:
    type_text('rio -i rc'); key('ret'); time.sleep(2)
s.close()
PY

echo
if [ "$RIO" = 1 ]; then
	echo "9front is up at a rio desktop."
else
	echo "9front is up at the console (no rio, no pointer needed)."
fi
case $MODE in
gtk)
	echo "  A QEMU window should have opened on $DISPLAY."
	echo "  The console is already logged in as glenda."
	;;
vnc)
	echo "  Connect with one of:"
	echo "    remmina -c vnc://127.0.0.1:$port"
	echo "    virt-viewer --connect vnc://127.0.0.1:$port"
	;;
esac
echo
echo "  Inside the VM, add your key once per boot:"
echo "    echo 'key proto=dp9ik dom=rentonsoftworks.coin user=scott !password=...' >/mnt/factotum/ctl"
echo "  then: rcpu -h 10.0.2.2 -u scott"
echo "  Monitor: $RUN/mon.sock   (screendump, we can drive it from here)"
echo
echo "Press Ctrl-C to stop the VM."

# Stay in the foreground so Ctrl-C tears the VM down.
while :; do
	sleep 3600 &
	wait $! 2>/dev/null || true
done
