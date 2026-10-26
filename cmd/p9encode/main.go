// p9encode turns raw RGBA frames into the command stream a Plan 9 /dev/draw
// accepts, using the p9wl tile pipeline. It is the smallest useful consumer of
// package p9wl and a way to inspect that stream without a 9front machine.
//
// Encode (one or more frames, W*H*4 bytes each, concatenated):
//
//	ffmpeg -i in.mp4 -vf scale=1024:672 -pix_fmt rgba -f rawvideo - \
//	  | p9encode -size 1024x672 > stream
//
// Decode (reconstruct the final image, or check that a stream is valid):
//
//	p9encode -size 1024x672 -decode < stream > out.rgba
//
// Writing "stream" to /dev/draw is left to the caller: the image IDs are
// whatever is free on that device (p9wl reads them from dev/draw/new).
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/kiljoy001/rcpud/pkg/p9wl"
)

type sink struct{ w io.Writer }

func (s sink) WriteCmd(p []byte) (int, error) { return s.w.Write(p) }

func main() {
	var (
		size   = flag.String("size", "", "frame size, WxH (required)")
		image  = flag.Uint("id", 1, "image id to draw into")
		delta  = flag.Uint("delta", 2, "image id to use for alpha deltas")
		decode = flag.Bool("decode", false, "decode a command stream instead of encoding frames")
		batch  = flag.Int("batch", 32*1024, "maximum bytes per draw write")
	)
	flag.Parse()

	w, h, err := parseSize(*size)
	if err != nil {
		fatal("%v", err)
	}

	if *decode {
		if err := runDecode(w, h, uint32(*image), os.Stdin, os.Stdout); err != nil {
			fatal("decode: %v", err)
		}
		return
	}
	if err := runEncode(w, h, uint32(*image), uint32(*delta), *batch, os.Stdin, os.Stdout); err != nil {
		fatal("encode: %v", err)
	}
}

func runEncode(w, h int, imageID, deltaID uint32, batch int, in io.Reader, out io.Writer) error {
	screen, err := p9wl.NewScreen(sink{out}, w, h, imageID, deltaID, batch)
	if err != nil {
		return err
	}

	frame := p9wl.NewFrame(w, h)
	size := w * h * 4
	frames := 0
	var sent, raw int
	for {
		n, err := io.ReadFull(in, frame.Pix)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			if n != 0 {
				return fmt.Errorf("partial frame: %d of %d bytes", n, size)
			}
			break
		}
		if err != nil {
			return err
		}
		st, err := screen.Present(frame)
		if err != nil {
			return err
		}
		frames++
		sent += st.BytesSent
		raw += st.BytesRaw
	}
	if frames == 0 {
		return fmt.Errorf("no frames on input")
	}
	fmt.Fprintf(os.Stderr, "p9encode: %d frames, %d bytes sent for %d raw (%.1f%%)\n",
		frames, sent, raw, 100*float64(sent)/float64(raw))
	return nil
}

func runDecode(w, h int, imageID uint32, in io.Reader, out io.Writer) error {
	dev := p9wl.NewDevice()
	buf := make([]byte, 64*1024)
	for {
		n, err := in.Read(buf)
		if n > 0 {
			if aerr := dev.Apply(buf[:n]); aerr != nil {
				return aerr
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	img := dev.Image(imageID)
	if img == nil {
		return fmt.Errorf("stream never allocated image %d", imageID)
	}
	_, err := out.Write(img.Pix)
	return err
}

func parseSize(s string) (int, int, error) {
	var w, h int
	if _, err := fmt.Sscanf(s, "%dx%d", &w, &h); err != nil {
		return 0, 0, fmt.Errorf("bad -size %q, want WxH", s)
	}
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("bad -size %q", s)
	}
	return w, h, nil
}

func fatal(format string, a ...interface{}) {
	fmt.Fprintf(os.Stderr, "p9encode: "+format+"\n", a...)
	os.Exit(1)
}
