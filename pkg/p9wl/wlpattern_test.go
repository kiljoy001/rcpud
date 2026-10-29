package p9wl

import (
	"os"
	"testing"
)

// TestWlpatternStream replays a draw stream recorded from the real p9wl C
// compositor while util/wlpattern was its Wayland client. It is the external
// counterpart to the synthetic golden vectors: the stream was produced by code
// this package did not write, and it exercises the separate mask origin and
// the 1x1 replicated mask that p9wl uses for opaque draws.
func TestWlpatternStream(t *testing.T) {
	stream, err := os.ReadFile("testdata/wlpattern.draw")
	if err != nil {
		t.Fatal(err)
	}

	dev := NewDevice()
	// Image 0 is devdraw's screen and is implicit outside the stream.
	if err := dev.Apply(AppendAlloc(nil, 0, 0, 0, ChanXRGB32, false,
		Rect{0, 0, 320, 240}, Rect{0, 0, 320, 240}, 0)); err != nil {
		t.Fatal(err)
	}
	if err := dev.Apply(stream); err != nil {
		t.Fatalf("apply stream: %v", err)
	}
	if dev.Flushes != 1 {
		t.Errorf("flushes = %d, want 1", dev.Flushes)
	}

	img := dev.Image(0)
	if img == nil {
		t.Fatal("stream never drew to image 0")
	}
	if img.W != 320 || img.H != 240 {
		t.Fatalf("screen is %dx%d, want 320x240", img.W, img.H)
	}

	// wlpattern fills a 320x240 window; the recording includes the border
	// between the window rectangle and the devdraw screen, so compare up to a
	// small translation rather than assuming they share an origin.
	const maxShift = 8
	best, bestDX, bestDY := 0.0, 0, 0
	for dy := -maxShift; dy <= maxShift; dy++ {
		for dx := -maxShift; dx <= maxShift; dx++ {
			ok, total := 0, 0
			for y := maxShift; y < img.H-maxShift; y += 7 {
				for x := maxShift; x < img.W-maxShift; x += 7 {
					total++
					if pixelRGB(img, x, y) == wlpatternRGB(x+dx, y+dy) {
						ok++
					}
				}
			}
			if r := float64(ok) / float64(total); r > best {
				best, bestDX, bestDY = r, dx, dy
			}
		}
	}
	if best < 0.95 {
		t.Errorf("best pattern match is %.3f at shift (%d,%d), want >= 0.95",
			best, bestDX, bestDY)
	}

	// A mostly-black screen would make the match meaningless.
	nonBlack := 0
	for i := 0; i+4 <= len(img.Pix); i += 4 {
		if img.Pix[i]|img.Pix[i+1]|img.Pix[i+2] != 0 {
			nonBlack++
		}
	}
	if nonBlack < img.W*img.H*3/4 {
		t.Errorf("only %d/%d non-black pixels", nonBlack, img.W*img.H)
	}
}

func pixelRGB(img *Frame, x, y int) [3]byte {
	i := (y*img.W + x) * 4
	// XRGB32 is little-endian in memory: B, G, R, X.
	return [3]byte{img.Pix[i+2], img.Pix[i+1], img.Pix[i]}
}

// wlpatternRGB is util/wlpattern/wlpattern.c's fill() in RGB order.
func wlpatternRGB(x, y int) [3]byte {
	const w, h = 320, 240
	c := [3]byte{0xC0, 0x20, 0x20} // red field
	if x >= w/2 {
		c = [3]byte{0x20, 0x20, 0xC0} // blue right half
	}
	if x >= w/8 && x < w/8+w/4 && y >= h/8 && y < h/8+h/4 {
		c = [3]byte{0x20, 0xC0, 0x20} // green square, top left
	}
	if y >= h*3/4 && y < h*3/4+16 {
		c = [3]byte{0xF0, 0xF0, 0xF0} // text-like stripe
		if (x/6)%2 == 0 {
			c = [3]byte{0x10, 0x10, 0x10}
		}
	}
	return c
}
