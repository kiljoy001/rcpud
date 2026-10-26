package p9wl_test

import (
	"fmt"

	"github.com/kiljoy001/rcpud/pkg/p9wl"
)

// sinkFunc adapts a function to p9wl.Sink.
type sinkFunc func([]byte) (int, error)

func (f sinkFunc) WriteCmd(p []byte) (int, error) { return f(p) }

// Example shows the whole path: allocate images on a draw device, present a
// frame, then present it again unchanged. The Device here stands in for
// /dev/draw; against a real machine the Sink writes to dev/draw through a 9P
// client.
func Example() {
	const w, h = 320, 200

	dev := p9wl.NewDevice()
	sink := sinkFunc(func(p []byte) (int, error) {
		if err := dev.Apply(p); err != nil {
			return 0, err
		}
		return len(p), nil
	})

	screen, err := p9wl.NewScreen(sink, w, h, 1, 2, 32*1024)
	if err != nil {
		panic(err)
	}

	frame := p9wl.NewFrame(w, h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			if y%9 == 0 && x%4 != 0 {
				frame.Pix[i], frame.Pix[i+1], frame.Pix[i+2] = 0x10, 0x10, 0x10
			} else {
				frame.Pix[i], frame.Pix[i+1], frame.Pix[i+2] = 0xF0, 0xF0, 0xF0
			}
			frame.Pix[i+3] = 0xFF
		}
	}

	first, err := screen.Present(frame)
	if err != nil {
		panic(err)
	}
	again, err := screen.Present(frame)
	if err != nil {
		panic(err)
	}

	fmt.Printf("first: %d tiles, %d bytes\n", first.Dirty, first.BytesSent)
	fmt.Printf("again: %d tiles, %d bytes\n", again.Dirty, again.BytesSent)

	// Output:
	// first: 260 tiles, 25881 bytes
	// again: 0 tiles, 1 bytes
}

// ExampleDetectShift shows scroll detection. prev contains a textured frame;
// cur is the same content moved by (7, -3). The recovered shift is what you
// would send to /dev/draw as a blit, and it needs no pixel transfer.
func ExampleDetectShift() {
	const n = 128
	prev := p9wl.NewFrame(n, n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			i := (y*n + x) * 4
			v := byte((x*7 + y*13) & 0xFF)
			prev.Pix[i], prev.Pix[i+1], prev.Pix[i+2], prev.Pix[i+3] = v, v/2, byte(x^y), 0xFF
		}
	}

	cur := p9wl.NewFrame(n, n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			sx, sy := x-7, y+3
			if sx < 0 || sy < 0 || sx >= n || sy >= n {
				continue
			}
			copy(cur.Pix[(y*n+x)*4:], prev.Pix[(sy*n+sx)*4:(sy*n+sx)*4+4])
		}
	}

	dx, dy, ok := p9wl.DetectShift(cur, prev, p9wl.Rect{0, 0, n, n}, 32)
	fmt.Printf("shift (%d, %d) ok=%v\n", dx, dy, ok)

	// Output:
	// shift (7, -3) ok=true
}
