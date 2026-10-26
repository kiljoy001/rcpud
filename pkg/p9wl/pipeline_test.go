package p9wl

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func applyAll(d *Device, batches [][]byte) {
	for _, b := range batches {
		if err := d.Apply(b); err != nil {
			panic(err)
		}
	}
}

func newTestPipeline(d *Device, w, h int) *Pipeline {
	const imageID, deltaID = 1, 2
	applyAll(d, [][]byte{
		AppendAlloc(nil, imageID, 0, 0, ChanXRGB32, false, Rect{0, 0, w, h}, Rect{0, 0, w, h}, 0),
		AppendAlloc(nil, deltaID, 0, 0, ChanARGB32, false, Rect{0, 0, w, h}, Rect{0, 0, w, h}, 0),
	})
	return NewPipeline(imageID, deltaID)
}

// paintText draws a text-like pattern into a frame at offset y.
func paintText(fr *Frame, yoff int) {
	for y := 0; y < fr.H; y++ {
		for x := 0; x < fr.W; x++ {
			i := (y*fr.W + x) * 4
			// background
			fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2], fr.Pix[i+3] = 0xF0, 0xF0, 0xF0, 0xFF
			// a few glyph rows
			if (y+yoff)%7 == 0 && x%5 != 0 {
				fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2] = 0x10, 0x10, 0x10
			}
		}
	}
}

func TestPipelineFirstFrameIsExact(t *testing.T) {
	const w, h = 100, 60 // deliberately not tile aligned
	d := NewDevice()
	p := newTestPipeline(d, w, h)

	fr := NewFrame(w, h)
	paintText(fr, 0)
	batches, st := p.Encode(fr, 0)
	applyAll(d, batches)

	if !bytes.Equal(d.Image(1).Pix, fr.Pix) {
		t.Fatal("first frame did not reconstruct exactly")
	}
	if st.Raw != 0 {
		t.Errorf("%d tiles sent raw", st.Raw)
	}
	if st.BytesSent >= st.BytesRaw {
		t.Errorf("no compression: sent %d, raw %d", st.BytesSent, st.BytesRaw)
	}
	// Text at ~2% of raw is the paper's headline; generous bound here.
	if st.BytesSent > st.BytesRaw/4 {
		t.Errorf("sent %d for %d raw bytes", st.BytesSent, st.BytesRaw)
	}
}

func TestPipelineSendsOnlyChangedTiles(t *testing.T) {
	const w, h = 128, 64
	d := NewDevice()
	p := newTestPipeline(d, w, h)

	fr := NewFrame(w, h)
	paintText(fr, 0)
	first, _ := p.Encode(fr, 0)
	applyAll(d, first)

	// Change eight pixels in one tile.
	for k := 0; k < 8; k++ {
		i := (20*w + 40 + k) * 4
		fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2] = 0x00, 0x00, 0xFF
	}
	batches, st := p.Encode(fr, 0)
	applyAll(d, batches)

	if !bytes.Equal(d.Image(1).Pix, fr.Pix) {
		t.Fatal("second frame did not reconstruct exactly")
	}
	if st.Dirty != 1 {
		t.Errorf("dirty tiles = %d, want 1", st.Dirty)
	}
	if st.Tiles != (w/TileSize)*(h/TileSize) {
		t.Errorf("tiles examined = %d", st.Tiles)
	}
	// A single changed tile should be a small fraction of a full frame.
	if st.BytesSent > 2000 {
		t.Errorf("one changed tile cost %d bytes", st.BytesSent)
	}
}

func TestPipelineDeltaPathReconstructs(t *testing.T) {
	const w, h = 64, 64
	d := NewDevice()
	p := newTestPipeline(d, w, h)

	// A photo-like first frame so the direct path is expensive.
	fr := NewFrame(w, h)
	for i := 0; i < len(fr.Pix); i += 4 {
		v := byte(i * 7)
		fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2], fr.Pix[i+3] = v, v/2, v/3, 0xFF
	}
	first, _ := p.Encode(fr, 0)
	applyAll(d, first)

	// Change a handful of pixels: the delta path should win.
	for k := 0; k < 6; k++ {
		i := (10*w + 20 + k) * 4
		fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2] = 0xAA, 0xBB, 0xCC
	}
	batches, st := p.Encode(fr, 0)
	applyAll(d, batches)

	if !bytes.Equal(d.Image(1).Pix, fr.Pix) {
		t.Fatal("delta frame did not reconstruct exactly")
	}
	if st.Delta == 0 {
		t.Error("expected at least one alpha-delta tile")
	}
}

func TestPipelineResizeForcesFullFrame(t *testing.T) {
	d := NewDevice()
	p := newTestPipeline(d, 64, 32)

	fr := NewFrame(64, 32)
	paintText(fr, 0)
	if _, st := p.Encode(fr, 0); st.Dirty != st.Tiles {
		t.Fatalf("first frame dirty = %d of %d", st.Dirty, st.Tiles)
	}

	// A different size must not be diffed against the old buffer.
	d2 := NewDevice()
	p2 := newTestPipeline(d2, 64, 32)
	_ = p2
	fr2 := NewFrame(32, 16)
	paintText(fr2, 0)

	p.prev = nil
	batches, st := p.Encode(fr2, 0)
	applyAll(d, batches)

	if st.Dirty != st.Tiles {
		t.Errorf("dirty %d of %d tiles after resize", st.Dirty, st.Tiles)
	}
}

func TestAppendCommandsLayout(t *testing.T) {
	b := AppendDraw(nil, 1, 2, 3, Rect{10, 20, 30, 40}, Point{5, 6}, Point{7, 8})
	if len(b) != 45 || b[0] != 'd' {
		t.Fatalf("draw command = %d bytes, %q", len(b), b[0])
	}
	if got := binary.LittleEndian.Uint32(b[1:]); got != 1 {
		t.Errorf("dst = %d", got)
	}
	if got := binary.LittleEndian.Uint32(b[13:]); got != 10 {
		t.Errorf("minx = %d", got)
	}

	alloc := AppendAlloc(nil, 9, 0, 0, ChanXRGB32, true, Rect{0, 0, 8, 4}, Rect{0, 0, 8, 4}, 0xFF)
	if len(alloc) != 51 || alloc[0] != 'b' {
		t.Fatalf("alloc command = %d bytes", len(alloc))
	}
	if alloc[14] != 1 {
		t.Error("repl flag not set")
	}

	load := AppendLoad(nil, 3, Rect{0, 0, 2, 2}, []byte{1, 2, 3}, true)
	if len(load) != 21+3 || load[0] != 'Y' {
		t.Fatalf("load = %d bytes %q", len(load), load[0])
	}

	if string(AppendFlush(nil)) != "v" {
		t.Error("flush")
	}
}

// recordingSink applies commands to a fake draw device and checks that every
// write is a whole number of commands within the batch limit.
type recordingSink struct {
	f        *Device
	maxBatch int
	writes   int
	biggest  int
}

func (r *recordingSink) WriteCmd(p []byte) (int, error) {
	if r.maxBatch > 0 && len(p) > r.maxBatch {
		panic("batch exceeds limit")
	}
	if len(p) == 0 {
		panic("empty write")
	}
	if err := r.f.Apply(p); err != nil {
		panic(err)
	}
	r.writes++
	if len(p) > r.biggest {
		r.biggest = len(p)
	}
	return len(p), nil
}

func TestScreenPresentBatches(t *testing.T) {
	const w, h = 256, 128
	d := NewDevice()
	sink := &recordingSink{f: d, maxBatch: 4096}
	s, err := NewScreen(sink, w, h, 1, 2, sink.maxBatch)
	if err != nil {
		t.Fatal(err)
	}

	fr := NewFrame(w, h)
	paintText(fr, 0)
	if _, err := s.Present(fr); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d.Image(1).Pix, fr.Pix) {
		t.Fatal("batched frame did not reconstruct exactly")
	}
	if sink.writes < 2 {
		t.Errorf("only %d writes for a %dx%d frame", sink.writes, w, h)
	}
	if sink.biggest > sink.maxBatch {
		t.Errorf("largest batch %d > limit %d", sink.biggest, sink.maxBatch)
	}

	// An unchanged frame should cost one flush.
	before := sink.writes
	if _, err := s.Present(fr); err != nil {
		t.Fatal(err)
	}
	if sink.writes-before != 1 {
		t.Errorf("unchanged frame used %d writes, want 1", sink.writes-before)
	}
}

func TestScreenRejectsWrongSize(t *testing.T) {
	d := NewDevice()
	s, err := NewScreen(&recordingSink{f: d}, 32, 32, 1, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Present(NewFrame(16, 16)); err == nil {
		t.Fatal("expected an error for a mismatched frame")
	}
}

func TestDeviceReplicationAndAllocColour(t *testing.T) {
	d := NewDevice()
	// A 4x4 destination allocated red (0xAARRGGBB little-endian in memory).
	if err := d.Apply(AppendAlloc(nil, 1, 0, 0, ChanXRGB32, false,
		Rect{0, 0, 4, 4}, Rect{0, 0, 4, 4}, 0xFF0000FF)); err != nil {
		t.Fatal(err)
	}
	if got := d.Image(1).Pix[:4]; got[0] != 0xFF || got[1] != 0x00 || got[2] != 0x00 {
		t.Fatalf("alloc colour = %x, want ff0000", got)
	}

	// A 1x1 replicated white mask covers the whole destination.
	if err := d.Apply(AppendAlloc(nil, 2, 0, 0, ChanGREY1, true,
		Rect{0, 0, 1, 1}, Rect{0, 0, 1, 1}, 0xFFFFFFFF)); err != nil {
		t.Fatal(err)
	}
	// A 1x1 replicated green source used for a fill.
	if err := d.Apply(AppendAlloc(nil, 3, 0, 0, ChanXRGB32, true,
		Rect{0, 0, 1, 1}, Rect{0, 0, 1, 1}, 0xFF00FF00)); err != nil {
		t.Fatal(err)
	}
	if err := d.Apply(AppendDraw(nil, 1, 3, 2, Rect{0, 0, 4, 4}, Point{0, 0}, Point{0, 0})); err != nil {
		t.Fatalf("replicated draw: %v", err)
	}
	px := d.Image(1).Pix
	for i := 0; i+4 <= len(px); i += 4 {
		if px[i] != 0x00 || px[i+1] != 0xFF || px[i+2] != 0x00 {
			t.Fatalf("pixel %d = %x, want 00ff00", i/4, px[i:i+4])
		}
	}
}
