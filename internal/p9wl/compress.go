// Package p9wl implements the Plan 9 side of a p9wl-style framebuffer
// encoder: the compressed image format, the /dev/draw command encoding, and
// the tile pipeline that turns consecutive frames into draw commands.
//
// It is a Go port of the portable half of github.com/maksym-radziwill/p9wl
// (draw/compress.c, draw/draw_helpers.h). The Wayland compositor itself is
// not ported: that half is wlroots, and reimplementing wlroots is exactly what
// the p9wl paper argues against. Frames come from a FrameSource.
package p9wl

import (
	"bytes"
	"errors"
)

const (
	// TileSize is the tile edge length used by /dev/draw updates.
	TileSize = 16
	// AlphaDeltaOverhead is the cost of switching a tile to the delta path.
	AlphaDeltaOverhead = 45
	// MaxCompressed bounds one encoded tile.
	MaxCompressed = TileSize*TileSize*4 + 1024

	hashBits = 10
	hashSize = 1 << hashBits
	hashMask = hashSize - 1
)

var (
	errShort  = errors.New("p9wl: truncated compressed image")
	errOffset = errors.New("p9wl: back-reference before start of data")
)

var zeroPixel = [4]byte{}

// tileEncoder carries the LZ77 match table and scratch buffers between tiles.
// It is not safe for concurrent use; one encoder belongs to one worker.
type tileEncoder struct {
	pos [hashSize]uint32
	gen [hashSize]uint32
	n   uint32

	direct   []byte
	delta    []byte
	deltaRaw []byte
}

func (e *tileEncoder) prepare(rawSize int) {
	if cap(e.direct) < rawSize*2+1024 {
		e.direct = make([]byte, rawSize*2+1024)
	}
	if cap(e.delta) < rawSize*2+1024 {
		e.delta = make([]byte, rawSize*2+1024)
	}
	if cap(e.deltaRaw) < rawSize {
		e.deltaRaw = make([]byte, rawSize)
	}
}

func hash3(p []byte) uint32 {
	return (uint32(p[0])<<5 ^ uint32(p[1])<<2 ^ uint32(p[2])) & hashMask
}

// encodeSolidTile writes a solid-colour tile as one literal pixel followed by
// row and column back-references.
func encodeSolidTile(dst []byte, pixel []byte, h int) int {
	out := 0
	dst[out] = 0x83 // literal run of 4
	out++
	copy(dst[out:], pixel[:4])
	out += 4

	// First row: fill the remaining 60 bytes from the single pixel.
	dst[out] = (31 << 2) | 0
	dst[out+1] = 3 // len 34, offset 4
	out += 2
	dst[out] = (23 << 2) | 0
	dst[out+1] = 3 // len 26, offset 4
	out += 2

	// Remaining rows: each row copies the one above.
	for row := 1; row < h; row++ {
		dst[out] = (31 << 2) | 0
		dst[out+1] = 63 // len 34, offset 64
		out += 2
		dst[out] = (27 << 2) | 0
		dst[out+1] = 63 // len 30, offset 64
		out += 2
	}
	return out
}

// lz77Compress encodes raw as Plan 9 compressed image data, returning 0 if dst
// is too small.
func lz77Compress(dst, raw []byte, bytesPerRow int, enc *tileEncoder) int {
	h := len(raw) / bytesPerRow
	enc.n++
	if enc.n == 0 {
		enc.gen = [hashSize]uint32{}
		enc.n = 1
	}
	gen := enc.n

	out := 0
	var lit [128]byte
	nlit := 0

	flush := func() bool {
		if nlit == 0 {
			return true
		}
		if out+1+nlit > len(dst) {
			return false
		}
		dst[out] = 0x80 | byte(nlit-1)
		copy(dst[out+1:], lit[:nlit])
		out += 1 + nlit
		nlit = 0
		return true
	}

	for row := 0; row < h; row++ {
		rowStart := row * bytesPerRow
		rowEnd := rowStart + bytesPerRow
		pos := rowStart

		// Fast path: the row is identical to the one above it.
		if row > 0 && bytes.Equal(raw[rowStart:rowEnd], raw[rowStart-bytesPerRow:rowEnd-bytesPerRow]) {
			if !flush() {
				return 0
			}
			remaining := bytesPerRow
			offCode := bytesPerRow - 1
			for remaining > 0 {
				length := remaining
				if length > 34 {
					length = 34
				}
				if out+2 > len(dst) {
					return 0
				}
				dst[out] = byte(((length - 3) << 2) | ((offCode >> 8) & 0x03))
				dst[out+1] = byte(offCode & 0xFF)
				out += 2
				remaining -= length
			}
			continue
		}

		for pos < rowEnd {
			best, boff := 0, 0
			maxlen := rowEnd - pos
			if maxlen > 34 {
				maxlen = 34
			}

			if maxlen >= 3 && pos >= 3 {
				hv := hash3(raw[pos:])
				candidate := int(enc.pos[hv])
				valid := enc.gen[hv] == gen && candidate > 0 && pos-candidate <= 256
				enc.gen[hv] = gen
				enc.pos[hv] = uint32(pos)

				if valid {
					off := pos - candidate
					length := 0
					for length < maxlen && raw[pos-off+length] == raw[pos+length] {
						length++
					}
					if length >= 3 {
						best, boff = length, off
					}
				}

				if best < maxlen && row > 0 {
					off := bytesPerRow
					if pos-off >= 0 {
						length := 0
						for length < maxlen && raw[pos-off+length] == raw[pos+length] {
							length++
						}
						if length > best {
							best, boff = length, off
						}
					}
				}
			}

			if best >= 3 {
				if !flush() {
					return 0
				}
				if out+2 > len(dst) {
					return 0
				}
				dst[out] = byte(((best - 3) << 2) | ((boff - 1) >> 8))
				dst[out+1] = byte((boff - 1) & 0xFF)
				out += 2
				pos += best
				continue
			}

			lit[nlit] = raw[pos]
			nlit++
			pos++
			if nlit == 128 || pos == rowEnd {
				if !flush() {
					return 0
				}
			}
		}
	}
	return out
}

// compressTileData compresses one tile. It returns 0 when the result would not
// save at least 25%.
func compressTileData(dst, raw []byte, bytesPerRow, h int, enc *tileEncoder) int {
	rawSize := h * bytesPerRow

	allZero := true
	for i := 0; i+4 <= rawSize; i += 4 {
		if raw[i]|raw[i+1]|raw[i+2]|raw[i+3] != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return encodeSolidTile(dst, zeroPixel[:], h)
	}

	solid := true
	for i := 4; i+4 <= rawSize; i += 4 {
		if !bytes.Equal(raw[i:i+4], raw[:4]) {
			solid = false
			break
		}
	}

	var out int
	if solid {
		out = encodeSolidTile(dst, raw, h)
	} else {
		out = lz77Compress(dst, raw, bytesPerRow, enc)
		if out == 0 {
			return 0
		}
	}
	if out >= rawSize*3/4 {
		return 0
	}
	return out
}

// alphaDelta builds the change mask p9wl sends instead of a tile: changed
// pixels carry 0xFF alpha, unchanged pixels are zero. The delta image is
// composited through its own alpha, so only changed pixels are drawn.
func alphaDelta(dst, cur, prev []byte) (int, bool) {
	changed := 0
	for i := 0; i+4 <= len(cur); i += 4 {
		if cur[i] != prev[i] || cur[i+1] != prev[i+1] || cur[i+2] != prev[i+2] {
			dst[i] = cur[i]
			dst[i+1] = cur[i+1]
			dst[i+2] = cur[i+2]
			dst[i+3] = 0xFF
			changed++
		} else {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = 0, 0, 0, 0
		}
	}
	return changed, changed > 0
}

// EncodeTile picks the smaller of a direct-compressed tile and an
// alpha-delta tile, writing into dst (which must hold MaxCompressed bytes).
// cur and prev are tile-local, row-major, 4 bytes per pixel; prev may be nil.
// The result is valid until the next EncodeTile call on this encoder.
func (e *tileEncoder) EncodeTile(dst, cur, prev []byte, w, h int) (data []byte, delta bool) {
	bytesPerRow := w * 4
	rawSize := bytesPerRow * h
	e.prepare(rawSize)
	if len(dst) < MaxCompressed {
		dst = make([]byte, MaxCompressed)
	}

	direct := 0
	if n := compressTileData(e.direct, cur, bytesPerRow, h, e); n > 0 {
		direct = n
	}

	if prev != nil {
		changed, ok := alphaDelta(e.deltaRaw[:rawSize], cur, prev)
		if ok && changed <= w*h*3/4 {
			if n := compressTileData(e.delta, e.deltaRaw[:rawSize], bytesPerRow, h, e); n > 0 {
				if direct == 0 || n+AlphaDeltaOverhead < direct {
					copy(dst, e.delta[:n])
					return dst[:n], true
				}
			}
		}
	}
	if direct == 0 {
		return nil, false
	}
	copy(dst, e.direct[:direct])
	return dst[:direct], false
}

// Decode decodes Plan 9 compressed image data into raw pixels. It is the
// inverse of the encoder.
func Decode(src, dst []byte) (int, error) {
	out := 0
	i := 0
	for i < len(src) {
		c := src[i]
		i++
		if c&0x80 != 0 {
			n := int(c&0x7F) + 1
			if i+n > len(src) || out+n > len(dst) {
				return 0, errShort
			}
			copy(dst[out:], src[i:i+n])
			i += n
			out += n
			continue
		}
		n := int(c>>2) + 3
		if i >= len(src) {
			return 0, errShort
		}
		off := (int(c&0x03)<<8 | int(src[i])) + 1
		i++
		if off > out || out+n > len(dst) {
			return 0, errOffset
		}
		start := out - off
		for k := 0; k < n; k++ {
			dst[out+k] = dst[start+k]
		}
		out += n
	}
	return out, nil
}
