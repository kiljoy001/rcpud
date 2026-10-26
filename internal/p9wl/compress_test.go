package p9wl

import (
	"bytes"
	"encoding/hex"
	"math/rand"
	"testing"
)

// golden vectors produced by the reference implementation:
// github.com/maksym-radziwill/p9wl draw/compress.c, compress_tile_direct()
// on 16x16 tiles. Regenerate with testdata/gen_golden.c.
var goldenVectors = []struct {
	name string
	tile []byte
	size int
	hex  string
}{
	{"zero", zeros(16 * 16 * 4), 69, "83000000007c035c037c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f"},
	{"solid", solid(16*16*4, 0xFF204060), 69, "83604020ff7c035c037c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f"},
	{"text", textTile(), 108, "86f0f0f0fff0f0f07c0350237c3f6c3f047b82101010087f7c072c27043b7c0380f0085b54277c3f6c3f7c3f6c3f04977cf7801008c33427043b7c0380f0083b54277c3f6c3f7c3f6c3f049734d77c0f801018d3043f7c0380f0582f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f"},
	{"gradient", gradientTile(), 147, "86000000ff0000007c03502383101000ff7c035c2383202000ff7c035c2383303000ff7c035c2383404000ff7c035c2383505000ff7c035c2383606000ff7c035c2383707000ff7c035c2383808000ff7c035c2383909000ff7c035c2383a0a000ff7c035c2383b0b000ff7c035c2383c0c000ff7c035c2383d0d000ff7c035c2383e0e000ff7c035c2383f0f000ff7c035c23"},
	{"random", randomTile(12345), 0, ""},
	{"rows", rowTile(), 552, "bf000000ff030300ff060600ff090900ff0c0c00ff0f0f00ff121200ff151500ff181800ff1b1b00ff1e1e00ff212100ff242400ff272700ff2a2a00ff2d2d00ff7c3f6c3fbf252500ff282800ff2b2b00ff2e2e00ff313100ff343400ff373700ff3a3a00ff3d3d00ff404000ff434300ff464600ff494900ff4c4c00ff4f4f00ff525200ff7c3f6c3fbf4a4a00ff4d4d00ff505000ff535300ff565600ff595900ff5c5c00ff5f5f00ff626200ff656500ff686800ff6b6b00ff6e6e00ff717100ff747400ff777700ff7c3f6c3fbf6f6f00ff727200ff757500ff787800ff7b7b00ff7e7e00ff818100ff848400ff878700ff8a8a00ff8d8d00ff909000ff939300ff969600ff999900ff9c9c00ff7c3f6c3fbf949400ff979700ff9a9a00ff9d9d00ffa0a000ffa3a300ffa6a600ffa9a900ffacac00ffafaf00ffb2b200ffb5b500ffb8b800ffbbbb00ffbebe00ffc1c100ff7c3f6c3fbfb9b900ffbcbc00ffbfbf00ffc2c200ffc5c500ffc8c800ffcbcb00ffcece00ffd1d100ffd4d400ffd7d700ffdada00ffdddd00ffe0e000ffe3e300ffe6e600ff7c3f6c3fbfdede00ffe1e100ffe4e400ffe7e700ffeaea00ffeded00fff0f000fff3f300fff6f600fff9f900fffcfc00ffffff00ff020200ff050500ff080800ff0b0b00ff7c3f6c3fbf030300ff060600ff090900ff0c0c00ff0f0f00ff121200ff151500ff181800ff1b1b00ff1e1e00ff212100ff242400ff272700ff2a2a00ff2d2d00ff303000ff7c3f6c3f"},
	{"single", singlePixelTile(), 79, "86202020ff2020207c0350237c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f643f8200ff00783f643f7c1b8120ff7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f7c3f6c3f"},
}

func zeros(n int) []byte { return make([]byte, n) }

func solid(n int, pxuint32 uint32) []byte {
	b := make([]byte, n)
	for i := 0; i+4 <= n; i += 4 {
		b[i] = byte(pxuint32)
		b[i+1] = byte(pxuint32 >> 8)
		b[i+2] = byte(pxuint32 >> 16)
		b[i+3] = byte(pxuint32 >> 24)
	}
	return b
}

func textTile() []byte {
	b := solid(16*16*4, 0xFFF0F0F0)
	for y := 2; y < 14; y += 4 {
		for x := 1; x < 15; x += 2 {
			i := (y*16 + x) * 4
			b[i], b[i+1], b[i+2], b[i+3] = 0x10, 0x10, 0x10, 0xFF
		}
	}
	return b
}

func gradientTile() []byte {
	b := make([]byte, 16*16*4)
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			i := (y*16 + x) * 4
			v := byte(y * 16)
			b[i] = v
			b[i+1] = v
			b[i+3] = 0xFF
		}
	}
	return b
}

func randomTile(seed int64) []byte {
	r := rand.New(rand.NewSource(seed))
	b := make([]byte, 16*16*4)
	for i := 0; i+4 <= len(b); i += 4 {
		b[i] = byte(r.Intn(256))
		b[i+1] = byte(r.Intn(256))
		b[i+2] = byte(r.Intn(256))
		b[i+3] = 0xFF
	}
	return b
}

func rowTile() []byte {
	b := make([]byte, 16*16*4)
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			i := (y*16 + x) * 4
			v := byte((y/2)*37 + x*3)
			b[i] = v
			b[i+1] = v
			b[i+3] = 0xFF
		}
	}
	return b
}

func singlePixelTile() []byte {
	b := solid(16*16*4, 0xFF202020)
	i := (5*16 + 7) * 4
	b[i], b[i+1], b[i+2], b[i+3] = 0x00, 0xFF, 0x00, 0xFF
	return b
}

// TestGoldenMatchesReference requires the Go encoder to reproduce p9wl's
// bytes exactly. A different-but-valid encoding would still decode, but
// byte equality is how we know the port is faithful.
func TestGoldenMatchesReference(t *testing.T) {
	for _, g := range goldenVectors {
		t.Run(g.name, func(t *testing.T) {
			enc := &tileEncoder{}
			dst := make([]byte, MaxCompressed)
			got, _ := enc.EncodeTile(dst, g.tile, nil, 16, 16)

			if g.size == 0 {
				if got != nil {
					t.Fatalf("expected no encoding (not enough savings), got %d bytes", len(got))
				}
				return
			}
			if len(got) != g.size {
				t.Fatalf("size = %d, want %d", len(got), g.size)
			}
			want, _ := hex.DecodeString(g.hex)
			if !bytes.Equal(got, want) {
				t.Fatalf("encoding differs from reference\n got %x\nwant %x", got, want)
			}
		})
	}
}

func TestDecodeRoundTrip(t *testing.T) {
	tiles := map[string][]byte{
		"zero":     zeros(16 * 16 * 4),
		"solid":    solid(16*16*4, 0xFF204060),
		"text":     textTile(),
		"gradient": gradientTile(),
		"rows":     rowTile(),
		"single":   singlePixelTile(),
	}
	for name, tile := range tiles {
		t.Run(name, func(t *testing.T) {
			enc := &tileEncoder{}
			dst := make([]byte, MaxCompressed)
			data, delta := enc.EncodeTile(dst, tile, nil, 16, 16)
			if data == nil {
				t.Fatalf("tile did not encode")
			}
			if delta {
				t.Fatalf("unexpected delta")
			}
			out := make([]byte, len(tile))
			n, err := Decode(data, out)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if n != len(tile) {
				t.Fatalf("decoded %d bytes, want %d", n, len(tile))
			}
			if !bytes.Equal(out, tile) {
				t.Fatal("decoded pixels differ from input")
			}
		})
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	if _, err := Decode([]byte{0x8f}, make([]byte, 64)); err == nil {
		t.Error("expected error for truncated literal run")
	}
	if _, err := Decode([]byte{0x00, 0x10}, make([]byte, 64)); err == nil {
		t.Error("expected error for out-of-range back-reference")
	}
}

func TestAlphaDelta(t *testing.T) {
	cur := solid(16*16*4, 0xFF101010)
	prev := solid(16*16*4, 0xFF101010)
	i := (3*16 + 4) * 4
	cur[i], cur[i+1], cur[i+2] = 0x20, 0x30, 0x40

	changed, ok := alphaDelta(make([]byte, len(cur)), cur, prev)
	if !ok || changed != 1 {
		t.Fatalf("changed = %d, ok = %v", changed, ok)
	}

	buf := make([]byte, len(cur))
	alphaDelta(buf, cur, prev)
	if buf[i+3] != 0xFF {
		t.Errorf("changed pixel alpha = %#x", buf[i+3])
	}
	if buf[0] != 0 || buf[1] != 0 || buf[2] != 0 || buf[3] != 0 {
		t.Errorf("unchanged pixel is not zero: %x", buf[:4])
	}
}

func TestEncodeTilePrefersDelta(t *testing.T) {
	// A frame that changes a handful of pixels should take the delta path:
	// the direct tile is incompressible, the delta is mostly zeros.
	prev := randomTile(7)
	cur := append([]byte(nil), prev...)
	for k := 0; k < 8; k++ {
		i := (3*16 + k) * 4
		cur[i], cur[i+1], cur[i+2] = 0xAA, 0xBB, 0xCC
	}

	enc := &tileEncoder{}
	dst := make([]byte, MaxCompressed)
	data, delta := enc.EncodeTile(dst, cur, prev, 16, 16)
	if !delta {
		t.Fatalf("expected the delta path, got %d bytes direct", len(data))
	}
	if len(data) > 200 {
		t.Fatalf("delta is %d bytes for 8 changed pixels", len(data))
	}
}
