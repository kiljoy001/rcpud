package p9wl

import "encoding/binary"

// Plan 9 channel descriptors used by /dev/draw.
const (
	ChanXRGB32 = 0x68081828
	ChanARGB32 = 0x48081828
	ChanGREY1  = 0x00000031
)

// Rect is a Plan 9 rectangle.
type Rect struct{ MinX, MinY, MaxX, MaxY int }

// Point is a Plan 9 source or mask origin.
type Point struct{ X, Y int }

func le32(b []byte, v uint32) { binary.LittleEndian.PutUint32(b, v) }

// AppendAlloc appends a 'b' image allocation command.
//
// /dev/draw images are allocated by writing a 'b' command to the draw file:
// the id, an optional screen to attach to, the pixel format, replication, the
// rectangle, the clip rectangle and the initial colour.
func AppendAlloc(dst []byte, id, screenID uint32, refresh byte, chanFormat uint32, repl bool, r, clip Rect, color uint32) []byte {
	start := len(dst)
	dst = append(dst, make([]byte, 51)...)
	b := dst[start:]
	b[0] = 'b'
	le32(b[1:], id)
	le32(b[5:], screenID)
	b[9] = refresh
	le32(b[10:], chanFormat)
	if repl {
		b[14] = 1
	}
	le32(b[15:], uint32(r.MinX))
	le32(b[19:], uint32(r.MinY))
	le32(b[23:], uint32(r.MaxX))
	le32(b[27:], uint32(r.MaxY))
	le32(b[31:], uint32(clip.MinX))
	le32(b[35:], uint32(clip.MinY))
	le32(b[39:], uint32(clip.MaxX))
	le32(b[43:], uint32(clip.MaxY))
	le32(b[47:], color)
	return dst
}

// AppendDraw appends a 'd' draw command (45 bytes).
func AppendDraw(dst []byte, dstID, srcID, maskID uint32, dr Rect, sp, mp Point) []byte {
	start := len(dst)
	dst = append(dst, make([]byte, 45)...)
	b := dst[start:]
	b[0] = 'd'
	le32(b[1:], dstID)
	le32(b[5:], srcID)
	le32(b[9:], maskID)
	le32(b[13:], uint32(dr.MinX))
	le32(b[17:], uint32(dr.MinY))
	le32(b[21:], uint32(dr.MaxX))
	le32(b[25:], uint32(dr.MaxY))
	le32(b[29:], uint32(sp.X))
	le32(b[33:], uint32(sp.Y))
	le32(b[37:], uint32(mp.X))
	le32(b[41:], uint32(mp.Y))
	return dst
}

// AppendLoad appends a load command plus data: 'Y' for Plan 9 compressed
// image data, 'y' for raw pixels.
func AppendLoad(dst []byte, id uint32, r Rect, data []byte, compressed bool) []byte {
	start := len(dst)
	dst = append(dst, make([]byte, 21)...)
	b := dst[start:]
	if compressed {
		b[0] = 'Y'
	} else {
		b[0] = 'y'
	}
	le32(b[1:], id)
	le32(b[5:], uint32(r.MinX))
	le32(b[9:], uint32(r.MinY))
	le32(b[13:], uint32(r.MaxX))
	le32(b[17:], uint32(r.MaxY))
	return append(dst, data...)
}

// AppendFlush appends the 'v' flush command.
func AppendFlush(dst []byte) []byte { return append(dst, 'v') }

// DecodeN decodes compressed image data until n pixels (n*4 bytes) have been
// produced, or src is exhausted. It returns the bytes consumed and produced.
// This is what a /dev/draw reader has to do: the compressed payload carries no
// length, only the image rectangle says when it is done.
func DecodeN(src, dst []byte, n int) (used, produced int, err error) {
	want := n * 4
	for used < len(src) && produced < want {
		c := src[used]
		used++
		if c&0x80 != 0 {
			run := int(c&0x7F) + 1
			if used+run > len(src) || produced+run > want {
				return 0, 0, errShort
			}
			copy(dst[produced:], src[used:used+run])
			used += run
			produced += run
			continue
		}
		length := int(c>>2) + 3
		if used >= len(src) {
			return 0, 0, errShort
		}
		off := (int(c&0x03)<<8 | int(src[used])) + 1
		used++
		if off > produced || produced+length > want {
			return 0, 0, errOffset
		}
		start := produced - off
		for k := 0; k < length; k++ {
			dst[produced+k] = dst[start+k]
		}
		produced += length
	}
	if produced != want {
		return 0, 0, errShort
	}
	return used, produced, nil
}
