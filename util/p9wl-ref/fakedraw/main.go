// fakedraw serves the minimum /dev tree p9wl needs, and records every byte
// written to draw/<id>/data so the stream can be decoded afterwards.
//
// Use it with util/wlpattern to reproduce pkg/p9wl/testdata/wlpattern.draw:
//
//	fakedraw -addr 127.0.0.1:5640 -out draw.bin -w 320 -h 240
//	P9WL_CLIENT=1 P9WL_W=320 P9WL_H=240 ./p9wl -h 127.0.0.1:5640
//	WAYLAND_DISPLAY=wayland-1 ./wlpattern

package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"

	"github.com/knusbaum/go9p"
	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

type recordFile struct {
	*fs.BaseFile
	mu  sync.Mutex
	out io.Writer
}

func (f *recordFile) Write(fid uint64, off uint64, data []byte) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.out.Write(data); err != nil {
		return 0, err
	}
	return uint32(len(data)), nil
}

func (f *recordFile) Read(fid uint64, off uint64, count uint64) ([]byte, error) {
	return nil, nil
}

type strFile struct {
	*fs.BaseFile
	data string
}

func (f *strFile) Read(fid uint64, off uint64, count uint64) ([]byte, error) {
	if off >= uint64(len(f.data)) {
		return nil, io.EOF
	}
	return []byte(f.data)[off:], nil
}

// field renders one fixed 12-byte field, as devdraw does.
func field(v int) string { return fmt.Sprintf("%11d ", v) }

func main() {
	addr := flag.String("addr", "127.0.0.1:5640", "listen address")
	out := flag.String("out", "draw.bin", "record file")
	w := flag.Int("w", 320, "screen width")
	h := flag.Int("h", 240, "screen height")
	flag.Parse()

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	user := "scott"
	fsys, root := fs.NewFS(user, user, 0755)

	// /dev/draw/new returns client id + screen rectangle in 12-byte fields.
	info := field(1) + field(0) + field(0) + field(0) +
		field(0) + field(0) + field(*w) + field(*h) +
		field(0) + field(0) + field(0) + field(0)

	drawDir := fs.NewStaticDir(fsys.NewStat("draw", user, user, 0755|proto.DMDIR))
	drawDir.AddChild(&strFile{BaseFile: newBase(fsys, "new", user), data: info})
	idDir := fs.NewStaticDir(fsys.NewStat("1", user, user, 0755|proto.DMDIR))
	idDir.AddChild(&recordFile{BaseFile: newBase(fsys, "data", user), out: f})
	idDir.AddChild(&strFile{BaseFile: newBase(fsys, "ctl", user), data: info})
	drawDir.AddChild(idDir)
	root.AddChild(drawDir)

	// /dev/winname is deliberately absent: p9wl then falls back to image 0,
	// which keeps this harness to the draw path.
	root.AddChild(&strFile{BaseFile: newBase(fsys, "wctl", user), data: field(0) + field(0) + field(*w) + field(*h)})

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("fakedraw on %s, recording to %s (%dx%d)", *addr, *out, *w, *h)
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go go9p.ServeReadWriter(c, c, fsys.Server())
	}
}

func newBase(fsys *fs.FS, name, user string) *fs.BaseFile {
	return fs.NewBaseFile(fsys.NewStat(name, user, user, 0666))
}
