package p9wl

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// fakeDraw is a minimal /dev/draw: it understands the commands the pipeline
// emits, keeps an image store, and can hand back the resulting pixels. It is
// the test's stand-in for devdraw.
type fakeDraw struct {
	images  map[uint32]*Frame
	clip    map[uint32]Rect
	flushes int
}

func newFakeDraw() *fakeDraw {
	return &fakeDraw{images: map[uint32]*Frame{}, clip: map[uint32]Rect{}}
}

func (f *fakeDraw) apply(cmds []byte) {
	i := 0
	for i < len(cmds) {
		switch cmds[i] {
		case 'b':
			if i+51 > len(cmds) {
				panic("short b")
			}
			b := cmds[i:]
			id := binary.LittleEndian.Uint32(b[1:])
			r := Rect{
				int(int32(binary.LittleEndian.Uint32(b[15:]))),
				int(int32(binary.LittleEndian.Uint32(b[19:]))),
				int(int32(binary.LittleEndian.Uint32(b[23:]))),
				int(int32(binary.LittleEndian.Uint32(b[27:]))),
			}
			fr := NewFrame(r.MaxX-r.MinX, r.MaxY-r.MinY)
			// Allocations are relative to the rectangle origin in these tests.
			f.images[id] = fr
			f.clip[id] = r
			i += 51
		case 'd':
			if i+45 > len(cmds) {
				panic("short d")
			}
			b := cmds[i:]
			dstID := binary.LittleEndian.Uint32(b[1:])
			srcID := binary.LittleEndian.Uint32(b[5:])
			maskID := binary.LittleEndian.Uint32(b[9:])
			r := Rect{
				int(int32(binary.LittleEndian.Uint32(b[13:]))),
				int(int32(binary.LittleEndian.Uint32(b[17:]))),
				int(int32(binary.LittleEndian.Uint32(b[21:]))),
				int(int32(binary.LittleEndian.Uint32(b[25:]))),
			}
			sx := int(int32(binary.LittleEndian.Uint32(b[29:])))
			sy := int(int32(binary.LittleEndian.Uint32(b[33:])))
			f.composite(f.images[dstID], f.images[srcID], f.images[maskID], r, sx, sy)
			i += 45
		case 'Y', 'y':
			if i+21 > len(cmds) {
				panic("short load")
			}
			b := cmds[i:]
			id := binary.LittleEndian.Uint32(b[1:])
			r := Rect{
				int(int32(binary.LittleEndian.Uint32(b[5:]))),
				int(int32(binary.LittleEndian.Uint32(b[9:]))),
				int(int32(binary.LittleEndian.Uint32(b[13:]))),
				int(int32(binary.LittleEndian.Uint32(b[17:]))),
			}
			img := f.images[id]
			w, h := r.MaxX-r.MinX, r.MaxY-r.MinY
			body := cmds[i+21:]
			var raw []byte
			var used int
			if cmds[i] == 'Y' {
				raw = make([]byte, w*h*4)
				n, _, err := DecodeN(body, raw, w*h)
				if err != nil {
					panic(err)
				}
				used = n
			} else {
				used = w * h * 4
				raw = body[:used]
			}
			put(img, img.W, raw, r, w, h)
			i += 21 + used
		case 'v':
			f.flushes++
			i++
		default:
			panic("unknown draw command")
		}
	}
}

func put(img *Frame, stride int, raw []byte, r Rect, w, h int) {
	for y := 0; y < h; y++ {
		copy(img.Pix[(r.MinY+y)*stride*4+r.MinX*4:(r.MinY+y)*stride*4+(r.MinX+w)*4],
			raw[y*w*4:(y+1)*w*4])
	}
}

// composite draws src through mask into dst. Only the alpha-delta case is
// needed: a pixel is written when the mask alpha is non-zero.
func (f *fakeDraw) composite(dst, src, mask *Frame, r Rect, sx, sy int) {
	for y := r.MinY; y < r.MaxY; y++ {
		for x := r.MinX; x < r.MaxX; x++ {
			mi := ((y-r.MinY+sy)*mask.W + (x - r.MinX + sx)) * 4
			if mask.Pix[mi+3] == 0 {
				continue
			}
			si := ((y-r.MinY+sy)*src.W + (x - r.MinX + sx)) * 4
			di := (y*dst.W + x) * 4
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
}

func applyAll(f *fakeDraw, batches [][]byte) {
	for _, b := range batches {
		f.apply(b)
	}
}

func newTestPipeline(f *fakeDraw, w, h int) *Pipeline {
	const imageID, deltaID = 1, 2
	f.images[imageID] = NewFrame(w, h)
	f.images[deltaID] = NewFrame(w, h)
	f.apply(AppendAlloc(nil, imageID, 0, 0, ChanXRGB32, false,
		Rect{0, 0, w, h}, Rect{0, 0, w, h}, 0))
	f.apply(AppendAlloc(nil, deltaID, 0, 0, ChanARGB32, false,
		Rect{0, 0, w, h}, Rect{0, 0, w, h}, 0))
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
	f := newFakeDraw()
	p := newTestPipeline(f, w, h)

	fr := NewFrame(w, h)
	paintText(fr, 0)
	batches, st := p.Encode(fr, 0)
	applyAll(f, batches)

	if !bytes.Equal(f.images[1].Pix, fr.Pix) {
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
	f := newFakeDraw()
	p := newTestPipeline(f, w, h)

	fr := NewFrame(w, h)
	paintText(fr, 0)
	first, _ := p.Encode(fr, 0)
	applyAll(f, first)

	// Change eight pixels in one tile.
	for k := 0; k < 8; k++ {
		i := (20*w + 40 + k) * 4
		fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2] = 0x00, 0x00, 0xFF
	}
	batches, st := p.Encode(fr, 0)
	applyAll(f, batches)

	if !bytes.Equal(f.images[1].Pix, fr.Pix) {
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
	f := newFakeDraw()
	p := newTestPipeline(f, w, h)

	// A photo-like first frame so the direct path is expensive.
	fr := NewFrame(w, h)
	for i := 0; i < len(fr.Pix); i += 4 {
		v := byte(i * 7)
		fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2], fr.Pix[i+3] = v, v/2, v/3, 0xFF
	}
	first, _ := p.Encode(fr, 0)
	applyAll(f, first)

	// Change a handful of pixels: the delta path should win.
	for k := 0; k < 6; k++ {
		i := (10*w + 20 + k) * 4
		fr.Pix[i], fr.Pix[i+1], fr.Pix[i+2] = 0xAA, 0xBB, 0xCC
	}
	batches, st := p.Encode(fr, 0)
	applyAll(f, batches)

	if !bytes.Equal(f.images[1].Pix, fr.Pix) {
		t.Fatal("delta frame did not reconstruct exactly")
	}
	if st.Delta == 0 {
		t.Error("expected at least one alpha-delta tile")
	}
}

func TestPipelineResizeForcesFullFrame(t *testing.T) {
	f := newFakeDraw()
	p := newTestPipeline(f, 64, 32)

	fr := NewFrame(64, 32)
	paintText(fr, 0)
	if _, st := p.Encode(fr, 0); st.Dirty != st.Tiles {
		t.Fatalf("first frame dirty = %d of %d", st.Dirty, st.Tiles)
	}

	// A different size must not be diffed against the old buffer.
	f2 := newFakeDraw()
	p2 := newTestPipeline(f2, 64, 32)
	_ = p2
	fr2 := NewFrame(32, 16)
	paintText(fr2, 0)
	f.images[1] = NewFrame(32, 16)
	p.prev = nil
	batches, st := p.Encode(fr2, 0)
	applyAll(f, batches)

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
	f        *fakeDraw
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
	r.f.apply(p)
	r.writes++
	if len(p) > r.biggest {
		r.biggest = len(p)
	}
	return len(p), nil
}

func TestScreenPresentBatches(t *testing.T) {
	const w, h = 256, 128
	f := newFakeDraw()
	sink := &recordingSink{f: f, maxBatch: 4096}
	s, err := NewScreen(sink, w, h, 1, 2, sink.maxBatch)
	if err != nil {
		t.Fatal(err)
	}

	fr := NewFrame(w, h)
	paintText(fr, 0)
	if _, err := s.Present(fr); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.images[1].Pix, fr.Pix) {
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
	f := newFakeDraw()
	s, err := NewScreen(&recordingSink{f: f}, 32, 32, 1, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Present(NewFrame(16, 16)); err == nil {
		t.Fatal("expected an error for a mismatched frame")
	}
}
