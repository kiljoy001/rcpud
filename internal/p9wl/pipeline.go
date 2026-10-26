package p9wl

import "bytes"

// Frame is one screen-sized buffer of 4-byte pixels, row-major.
type Frame struct {
	W, H int
	Pix  []byte
}

// NewFrame allocates a frame.
func NewFrame(w, h int) *Frame {
	return &Frame{W: w, H: h, Pix: make([]byte, w*h*4)}
}

// Stats describes one encoded frame.
type Stats struct {
	Tiles     int // tiles examined
	Dirty     int // tiles that changed
	Delta     int // tiles sent as an alpha delta
	Direct    int // tiles sent compressed
	Raw       int // tiles sent uncompressed
	BytesRaw  int // size of the raw dirty tiles
	BytesSent int // bytes written to the draw stream
}

// Pipeline turns successive frames into /dev/draw commands.
//
// It is the Go equivalent of p9wl's send path without the Wayland side: diff
// the tiles, pick the smaller of a compressed tile and an alpha delta, and
// append load/draw/flush commands. Damage tracking and FFT scroll detection
// are deliberately left to the caller and to a later step.
type Pipeline struct {
	imageID uint32
	deltaID uint32

	prev *Frame
	enc  tileEncoder

	curTile  []byte
	prevTile []byte
	result   []byte
	batch    []byte
}

// NewPipeline returns a pipeline that draws into imageID and uses deltaID for
// alpha-delta tiles. Both images must already exist in /dev/draw.
func NewPipeline(imageID, deltaID uint32) *Pipeline {
	return &Pipeline{
		imageID:  imageID,
		deltaID:  deltaID,
		curTile:  make([]byte, TileSize*TileSize*4),
		prevTile: make([]byte, TileSize*TileSize*4),
		result:   make([]byte, MaxCompressed),
	}
}

// Encode returns the commands that bring /dev/draw up to date with cur,
// split into batches of at most maxBatch bytes. Batches are cut only at
// command boundaries: a /dev/draw write must not end mid-command.
// The first frame is sent in full; later frames send only changed tiles.
func (p *Pipeline) Encode(cur *Frame, maxBatch int) ([][]byte, Stats) {
	st := Stats{}
	W, H := cur.W, cur.H

	first := p.prev == nil || p.prev.W != W || p.prev.H != H
	p.batch = p.batch[:0]
	var batches [][]byte
	cut := func(next int) {
		if maxBatch > 0 && len(p.batch) > 0 && len(p.batch)+next > maxBatch {
			batches = append(batches, append([]byte(nil), p.batch...))
			p.batch = p.batch[:0]
		}
	}

	for ty := 0; ty*TileSize < H; ty++ {
		for tx := 0; tx*TileSize < W; tx++ {
			x1, y1 := tx*TileSize, ty*TileSize
			x2, y2 := min(x1+TileSize, W), min(y1+TileSize, H)
			tw, th := x2-x1, y2-y1
			st.Tiles++

			curTile := gatherTile(p.curTile[:tw*th*4], cur, x1, y1, tw, th)
			var prevTile []byte
			if !first {
				prevTile = gatherTile(p.prevTile[:tw*th*4], p.prev, x1, y1, tw, th)
				if bytes.Equal(curTile, prevTile) {
					continue
				}
			}
			st.Dirty++
			st.BytesRaw += tw * th * 4

			data, delta := p.enc.EncodeTile(p.result, curTile, prevTile, tw, th)
			r := Rect{x1, y1, x2, y2}
			next := 21 + len(data)
			if data == nil {
				next = 21 + len(curTile)
			}
			if delta {
				next += 45
			}
			cut(next)
			if data == nil {
				st.Raw++
				p.batch = AppendLoad(p.batch, p.imageID, r, curTile, false)
				st.BytesSent += 21 + len(curTile)
				continue
			}
			if delta {
				st.Delta++
				p.batch = AppendLoad(p.batch, p.deltaID, r, data, true)
				// Composite the delta through its own alpha.
				p.batch = AppendDraw(p.batch, p.imageID, p.deltaID, p.deltaID, r,
					Point{x1, y1}, Point{x1, y1})
				st.BytesSent += len(data) + AlphaDeltaOverhead
			} else {
				st.Direct++
				p.batch = AppendLoad(p.batch, p.imageID, r, data, true)
				st.BytesSent += len(data)
			}
		}
	}

	if first {
		p.prev = NewFrame(W, H)
	}
	copy(p.prev.Pix, cur.Pix)
	p.batch = AppendFlush(p.batch)
	st.BytesSent++
	batches = append(batches, append([]byte(nil), p.batch...))
	return batches, st
}

// Reset forgets the previous frame, forcing the next Encode to send it all.
func (p *Pipeline) Reset() { p.prev = nil }

// gatherTile copies a tile out of a frame into dst.
func gatherTile(dst []byte, f *Frame, x1, y1, w, h int) []byte {
	stride := f.W * 4
	row := w * 4
	for y := 0; y < h; y++ {
		copy(dst[y*row:(y+1)*row], f.Pix[(y1+y)*stride+x1*4:(y1+y)*stride+x1*4+row])
	}
	return dst
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
