package p9wl

import "fmt"

// Sink accepts one complete /dev/draw write. A 9P client implements it by
// writing to the draw file at offset 0; the transport splits at iounit, so
// every call must already be a whole number of commands.
type Sink interface {
	WriteCmd(p []byte) (int, error)
}

// Screen owns the two images a p9wl-style session needs and presents frames
// into them. It is the bridge between a FrameSource and /dev/draw.
type Screen struct {
	sink     Sink
	p        *Pipeline
	imageID  uint32
	deltaID  uint32
	maxBatch int
	w, h     int
}

// NewScreen allocates the framebuffer and delta images on the draw device and
// returns a screen that presents into them. maxBatch bounds one 9P write; the
// usual value is the device iounit (about 32 KiB).
func NewScreen(sink Sink, w, h int, imageID, deltaID uint32, maxBatch int) (*Screen, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("p9wl: bad screen size %dx%d", w, h)
	}
	if maxBatch <= 0 {
		maxBatch = 32 * 1024
	}
	s := &Screen{
		sink:     sink,
		p:        NewPipeline(imageID, deltaID),
		imageID:  imageID,
		deltaID:  deltaID,
		maxBatch: maxBatch,
		w:        w,
		h:        h,
	}
	full := Rect{0, 0, w, h}
	if n, err := sink.WriteCmd(AppendAlloc(nil, imageID, 0, 0, ChanXRGB32, false, full, full, 0)); err != nil {
		return nil, fmt.Errorf("p9wl: allocate image: %w", err)
	} else if n <= 0 {
		return nil, fmt.Errorf("p9wl: allocate image: short write")
	}
	if _, err := sink.WriteCmd(AppendAlloc(nil, deltaID, 0, 0, ChanARGB32, false, full, full, 0)); err != nil {
		return nil, fmt.Errorf("p9wl: allocate delta: %w", err)
	}
	return s, nil
}

// Present sends a frame, writing only the tiles that changed since the last
// one. Frames must match the size given to NewScreen.
func (s *Screen) Present(f *Frame) (Stats, error) {
	if f.W != s.w || f.H != s.h {
		return Stats{}, fmt.Errorf("p9wl: frame is %dx%d, screen is %dx%d", f.W, f.H, s.w, s.h)
	}
	batches, st := s.p.Encode(f, s.maxBatch)
	for _, b := range batches {
		n, err := s.sink.WriteCmd(b)
		if err != nil {
			return st, err
		}
		if n != len(b) {
			return st, fmt.Errorf("p9wl: short draw write (%d of %d)", n, len(b))
		}
	}
	return st, nil
}

// Invalidate forces the next Present to send every tile, for example after the
// device reconnected or the window moved.
func (s *Screen) Invalidate() { s.p.Reset() }
