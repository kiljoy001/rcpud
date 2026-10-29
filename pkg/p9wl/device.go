package p9wl

import (
	"encoding/binary"
	"fmt"
)

// Device is an in-memory /dev/draw. It applies a command stream and keeps the
// resulting images, which makes it useful in two ways that do not need a
// 9front machine:
//
//   - as a test double for anything that writes draw commands
//   - as a stream inspector when a real client misbehaves
//
// It implements the subset of draw(3) this package emits: 'b' allocate,
// 'Y'/'y' load, 'd' draw, 'v' flush. Image coordinates are assumed to start
// at (0,0), which is what Screen allocates.
type Device struct {
	images  map[uint32]*Frame
	rects   map[uint32]Rect
	repl    map[uint32]bool
	Flushes int
}

// NewDevice returns an empty device.
func NewDevice() *Device {
	return &Device{images: map[uint32]*Frame{}, rects: map[uint32]Rect{}, repl: map[uint32]bool{}}
}

// Image returns the pixels of an allocated image, or nil.
func (d *Device) Image(id uint32) *Frame { return d.images[id] }

// Rect returns the allocation rectangle of an image.
func (d *Device) Rect(id uint32) Rect { return d.rects[id] }

// Apply executes a command stream.
func (d *Device) Apply(cmds []byte) error {
	i := 0
	for i < len(cmds) {
		op := cmds[i]
		switch op {
		case 'b':
			if i+51 > len(cmds) {
				return fmt.Errorf("p9wl: short allocate at %d", i)
			}
			b := cmds[i:]
			id := binary.LittleEndian.Uint32(b[1:])
			r := Rect{
				int(int32(binary.LittleEndian.Uint32(b[15:]))),
				int(int32(binary.LittleEndian.Uint32(b[19:]))),
				int(int32(binary.LittleEndian.Uint32(b[23:]))),
				int(int32(binary.LittleEndian.Uint32(b[27:]))),
			}
			if r.MaxX <= r.MinX || r.MaxY <= r.MinY {
				return fmt.Errorf("p9wl: bad allocate rectangle %v", r)
			}
			img := NewFrame(r.MaxX-r.MinX, r.MaxY-r.MinY)
			// The allocation carries an initial colour. For 32-bit channels
			// it is XRGB32 in little-endian order; for 1-bit masks any
			// non-zero value means opaque.
			color := binary.LittleEndian.Uint32(b[47:])
			if color != 0 {
				px := [4]byte{byte(color), byte(color >> 8), byte(color >> 16), byte(color >> 24)}
				for i := 0; i+4 <= len(img.Pix); i += 4 {
					copy(img.Pix[i:i+4], px[:])
				}
			}
			d.images[id] = img
			d.rects[id] = r
			d.repl[id] = b[14] != 0
			i += 51

		case 'd':
			if i+45 > len(cmds) {
				return fmt.Errorf("p9wl: short draw at %d", i)
			}
			b := cmds[i:]
			dstID := binary.LittleEndian.Uint32(b[1:])
			srcID := binary.LittleEndian.Uint32(b[5:])
			maskID := binary.LittleEndian.Uint32(b[9:])
			dst := d.images[dstID]
			src := d.images[srcID]
			mask := d.images[maskID]
			if dst == nil || src == nil || mask == nil {
				return fmt.Errorf("p9wl: draw at %d references an unallocated image (dst=%d src=%d mask=%d)", i, dstID, srcID, maskID)
			}
			r := Rect{
				int(int32(binary.LittleEndian.Uint32(b[13:]))),
				int(int32(binary.LittleEndian.Uint32(b[17:]))),
				int(int32(binary.LittleEndian.Uint32(b[21:]))),
				int(int32(binary.LittleEndian.Uint32(b[25:]))),
			}
			sx := int(int32(binary.LittleEndian.Uint32(b[29:])))
			sy := int(int32(binary.LittleEndian.Uint32(b[33:])))
			mx := int(int32(binary.LittleEndian.Uint32(b[37:])))
			my := int(int32(binary.LittleEndian.Uint32(b[41:])))
			if err := composite(dst, src, mask, d.repl[srcID], d.repl[maskID], r, sx, sy, mx, my); err != nil {
				return err
			}
			i += 45

		case 'Y', 'y':
			if i+21 > len(cmds) {
				return fmt.Errorf("p9wl: short load at %d", i)
			}
			b := cmds[i:]
			id := binary.LittleEndian.Uint32(b[1:])
			img := d.images[id]
			if img == nil {
				return fmt.Errorf("p9wl: load into unallocated image %d", id)
			}
			r := Rect{
				int(int32(binary.LittleEndian.Uint32(b[5:]))),
				int(int32(binary.LittleEndian.Uint32(b[9:]))),
				int(int32(binary.LittleEndian.Uint32(b[13:]))),
				int(int32(binary.LittleEndian.Uint32(b[17:]))),
			}
			w, h := r.MaxX-r.MinX, r.MaxY-r.MinY
			if w <= 0 || h <= 0 {
				return fmt.Errorf("p9wl: bad load rectangle %v", r)
			}
			body := cmds[i+21:]
			n := w * h * 4
			var raw []byte
			var used int
			if op == 'Y' {
				raw = make([]byte, n)
				u, _, err := DecodeN(body, raw, w*h)
				if err != nil {
					return err
				}
				used = u
			} else {
				if len(body) < n {
					return fmt.Errorf("p9wl: short raw load")
				}
				raw = body[:n]
				used = n
			}
			if err := putTile(img, raw, r, w, h); err != nil {
				return err
			}
			i += 21 + used

		case 'v':
			d.Flushes++
			i++

		default:
			return fmt.Errorf("p9wl: unknown draw command %q at %d", op, i)
		}
	}
	return nil
}

func putTile(img *Frame, raw []byte, r Rect, w, h int) error {
	if r.MinX < 0 || r.MinY < 0 || r.MaxX > img.W || r.MaxY > img.H {
		return fmt.Errorf("p9wl: load %v outside image %dx%d", r, img.W, img.H)
	}
	row := w * 4
	for y := 0; y < h; y++ {
		copy(img.Pix[(r.MinY+y)*img.W*4+r.MinX*4:(r.MinY+y)*img.W*4+(r.MinX+w)*4],
			raw[y*row:(y+1)*row])
	}
	return nil
}

// composite draws src through mask into dst. A pixel is written when the mask
// alpha is non-zero, which is how the alpha-delta path works.
func composite(dst, src, mask *Frame, srcRepl, maskRepl bool, r Rect, sx, sy, mx, my int) error {
	for y := r.MinY; y < r.MaxY; y++ {
		for x := r.MinX; x < r.MaxX; x++ {
			// The source and mask have independent origins; a replicated
			// image (a 1x1 colour or mask) applies everywhere.
			smx, smy := x-r.MinX+mx, y-r.MinY+my
			if maskRepl {
				smx, smy = 0, 0
			}
			if smx < 0 || smy < 0 || smx >= mask.W || smy >= mask.H {
				return fmt.Errorf("p9wl: mask origin (%d,%d) outside %dx%d image", smx, smy, mask.W, mask.H)
			}
			mi := (smy*mask.W + smx) * 4
			if mask.Pix[mi+3] == 0 {
				continue
			}
			px, py := x-r.MinX+sx, y-r.MinY+sy
			if srcRepl {
				px, py = 0, 0
			}
			if px < 0 || py < 0 || px >= src.W || py >= src.H {
				return fmt.Errorf("p9wl: source origin outside image")
			}
			si := (py*src.W + px) * 4
			di := (y*dst.W + x) * 4
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return nil
}
