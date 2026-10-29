// drawdump replays a recorded /dev/draw stream through the Go port's Device
// and writes the resulting screen as a PPM.  The checked-in recording is
// pkg/p9wl/testdata/wlpattern.draw; TestWlpatternStream does the same thing
// as a regression test.
package main

import (
	"flag"
	"log"
	"os"

	"github.com/kiljoy001/rcpud/pkg/p9wl"
)

func main() {
	in := flag.String("in", "pkg/p9wl/testdata/wlpattern.draw", "recorded stream")
	out := flag.String("out", "screen.ppm", "PPM output")
	w := flag.Int("w", 320, "screen width")
	h := flag.Int("h", 240, "screen height")
	flag.Parse()

	stream, err := os.ReadFile(*in)
	if err != nil {
		log.Fatal(err)
	}

	dev := p9wl.NewDevice()
	// Image 0 is the screen and is implicit in devdraw; allocate it here.
	if err := dev.Apply(p9wl.AppendAlloc(nil, 0, 0, 0, p9wl.ChanXRGB32, false,
		p9wl.Rect{0, 0, *w, *h}, p9wl.Rect{0, 0, *w, *h}, 0)); err != nil {
		log.Fatal(err)
	}
	if err := dev.Apply(stream); err != nil {
		log.Fatalf("apply after %d bytes: %v", len(stream), err)
	}

	img := dev.Image(0)
	if img == nil {
		log.Fatal("no screen image")
	}

	var nonBlack int
	for i := 0; i+4 <= len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			nonBlack++
		}
	}

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	f.WriteString("P6\n")
	f.WriteString(itoa(img.W) + " " + itoa(img.H) + "\n255\n")
	for i := 0; i+4 <= len(img.Pix); i += 4 {
		// XRGB32 is little-endian in memory: B, G, R, A.
		f.Write([]byte{img.Pix[i+2], img.Pix[i+1], img.Pix[i]})
	}
	log.Printf("decoded %d bytes, flushes=%d, non-black pixels=%d/%d -> %s",
		len(stream), dev.Flushes, nonBlack, img.W*img.H, *out)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}
