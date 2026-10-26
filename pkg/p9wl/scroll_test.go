package p9wl

import (
	"math/rand"
	"testing"
)

// textured fills a frame with a non-repeating pattern so phase correlation has
// something to lock onto.
func textured(f *Frame, seed int64) {
	r := rand.New(rand.NewSource(seed))
	for y := 0; y < f.H; y++ {
		for x := 0; x < f.W; x++ {
			i := (y*f.W + x) * 4
			// Smooth-ish noise with structure.
			v := byte((x*7 + y*13 + r.Intn(24)) & 0xFF)
			f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3] = v, v/2+v%3, byte(x^y), 0xFF
		}
	}
}

// shift returns a frame of size w x h containing src moved by (dx, dy).
func shift(src *Frame, dx, dy int) *Frame {
	dst := NewFrame(src.W, src.H)
	for y := 0; y < src.H; y++ {
		for x := 0; x < src.W; x++ {
			sx, sy := x-dx, y-dy
			if sx < 0 || sy < 0 || sx >= src.W || sy >= src.H {
				continue
			}
			copy(dst.Pix[(y*dst.W+x)*4:], src.Pix[(sy*src.W+sx)*4:(sy*src.W+sx)*4+4])
		}
	}
	return dst
}

func TestDetectShift(t *testing.T) {
	prev := NewFrame(128, 128)
	textured(prev, 1)

	tests := []struct{ dx, dy int }{
		{0, 0}, {5, 3}, {-7, 4}, {12, -9}, {0, 20}, {-15, 0},
	}
	for _, tt := range tests {
		cur := shift(prev, tt.dx, tt.dy)
		dx, dy, ok := DetectShift(cur, prev, Rect{0, 0, 128, 128}, 32)
		if !ok && (tt.dx != 0 || tt.dy != 0) {
			t.Fatalf("shift (%d,%d): no motion detected", tt.dx, tt.dy)
		}
		if tt.dx == 0 && tt.dy == 0 && ok {
			t.Fatalf("no motion reported as (%d,%d)", dx, dy)
		}
		if dx != tt.dx || dy != tt.dy {
			t.Errorf("shift (%d,%d) detected as (%d,%d)", tt.dx, tt.dy, dx, dy)
		}
	}
}

func TestDetectShiftUnaffectedByNoise(t *testing.T) {
	prev := NewFrame(96, 96)
	textured(prev, 2)
	cur := shift(prev, 6, -4)

	// Simulate the "mostly scrolled" case the paper describes: a sidebar of
	// the frame stays put while the rest moves.
	r := rand.New(rand.NewSource(3))
	for y := 0; y < 96; y++ {
		for x := 0; x < 20; x++ {
			i := (y*96 + x) * 4
			cur.Pix[i] = byte(r.Intn(256))
			cur.Pix[i+1] = byte(r.Intn(256))
			cur.Pix[i+2] = byte(r.Intn(256))
		}
	}

	dx, dy, ok := DetectShift(cur, prev, Rect{0, 0, 96, 96}, 24)
	if !ok {
		t.Fatal("no motion detected")
	}
	if dx != 6 || dy != -4 {
		t.Errorf("detected (%d,%d), want (6,-4)", dx, dy)
	}
}

func TestDetectShiftRejectsBadRegions(t *testing.T) {
	prev := NewFrame(64, 64)
	textured(prev, 4)
	if _, _, ok := DetectShift(prev, prev, Rect{0, 0, 8, 8}, 4); ok {
		t.Error("accepted a region that is too small")
	}
	if _, _, ok := DetectShift(prev, prev, Rect{0, 0, 300, 300}, 4); ok {
		t.Error("accepted a region that is too large")
	}
}

func BenchmarkDetectShift256(b *testing.B) {
	prev := NewFrame(256, 256)
	textured(prev, 5)
	cur := shift(prev, 7, -5)
	r := Rect{0, 0, 256, 256}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		DetectShift(cur, prev, r, 64)
	}
}
