//go:build rcpud

package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kiljoy001/rcpud/pkg/p9wl"
	"github.com/knusbaum/go9p"
	"github.com/knusbaum/go9p/client"
	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// recordingFile appends every write, ignoring offsets: devdraw commands are a
// stream, not a file.
type recordingFile struct {
	*fs.BaseFile
	mu  sync.Mutex
	buf []byte
}

func (f *recordingFile) Write(fid uint64, off uint64, data []byte) (uint32, error) {
	f.mu.Lock()
	f.buf = append(f.buf, data...)
	f.mu.Unlock()
	return uint32(len(data)), nil
}

func (f *recordingFile) Read(fid uint64, off uint64, count uint64) ([]byte, error) {
	return nil, nil
}

func (f *recordingFile) bytes() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.buf...)
}

type fixedFile struct {
	*fs.BaseFile
	data string
}

func (f *fixedFile) Read(fid uint64, off uint64, count uint64) ([]byte, error) {
	if off >= uint64(len(f.data)) {
		return nil, io.EOF
	}
	return []byte(f.data)[off:], nil
}

func field(v int) string { return fmt.Sprintf("%11d ", v) }

// fake9front serves the parts of /dev a p9wl session touches, and records the
// draw stream, so the whole proxy path can be tested without a 9front box.
type fake9front struct {
	cl    *client.Client
	draw  *recordingFile
	conn  net.Conn
	ln    net.Listener
	close func()
}

func startFake9front(t *testing.T, w, h int) *fake9front {
	t.Helper()
	user := "scott"
	fsys, root := fs.NewFS(user, user, 0755)

	info := field(1) + field(0) + field(0) + field(0) +
		field(0) + field(0) + field(w) + field(h) +
		field(0) + field(0) + field(0) + field(0)

	drawDir := fs.NewStaticDir(fsys.NewStat("draw", user, user, 0755|proto.DMDIR))
	drawDir.AddChild(&fixedFile{BaseFile: fs.NewBaseFile(fsys.NewStat("new", user, user, 0666)), data: info})
	idDir := fs.NewStaticDir(fsys.NewStat("1", user, user, 0755|proto.DMDIR))
	rec := &recordingFile{BaseFile: fs.NewBaseFile(fsys.NewStat("data", user, user, 0666))}
	idDir.AddChild(rec)
	idDir.AddChild(&fixedFile{BaseFile: fs.NewBaseFile(fsys.NewStat("ctl", user, user, 0444)), data: info})
	drawDir.AddChild(idDir)

	// An rcpu client exports the whole namespace, so devices live under dev/.
	// The session proxy must still publish them at the root for p9wl.
	devDir := fs.NewStaticDir(fsys.NewStat("dev", user, user, 0755|proto.DMDIR))
	devDir.AddChild(drawDir)
	for _, name := range []string{"kbd", "mouse", "snarf"} {
		devDir.AddChild(&fixedFile{BaseFile: fs.NewBaseFile(fsys.NewStat(name, user, user, 0666))})
	}
	root.AddChild(devDir)

	sock := filepath.Join(t.TempDir(), "9p")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go go9p.ServeReadWriter(c, c, fsys.Server())
		}
	}()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	cl, err := client.NewClient(conn, user, "")
	if err != nil {
		conn.Close()
		ln.Close()
		t.Fatal(err)
	}
	return &fake9front{cl: cl, draw: rec, conn: conn, ln: ln}
}

// TestGraphicsProxyCarriesRealP9WL runs the actual compositor against the
// session proxy and checks that its draw commands arrive on the client side
// and decode to a real frame.
func TestGraphicsProxyCarriesRealP9WL(t *testing.T) {
	bin := os.Getenv("P9WL_BIN")
	if bin == "" {
		if p, err := exec.LookPath("p9wl"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		t.Skip("set P9WL_BIN to a p9wl binary to run this test")
	}

	const w, h = 320, 240
	fake9 := startFake9front(t, w, h)
	defer func() {
		fake9.conn.Close()
		fake9.ln.Close()
	}()

	user := "scott"
	nsFS, nsRoot := newWritableFS(t, user)
	reg := addRemoteDevices(fake9.cl, nsFS, nsRoot, user)

	gfx, err := startGraphicsProxy(nsFS, reg)
	if err != nil {
		t.Fatal(err)
	}
	defer gfx.Close()

	if err := gfx.Launch(bin, ""); err != nil {
		t.Fatalf("launch p9wl: %v", err)
	}

	// Wait for the compositor to attach, allocate and present its first frame.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if len(fake9.draw.bytes()) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	stream := fake9.draw.bytes()
	if len(stream) == 0 {
		t.Fatal("compositor sent no draw commands through the proxy")
	}
	t.Logf("proxy carried %d bytes of draw commands", len(stream))

	dev := p9wl.NewDevice()
	if err := dev.Apply(p9wl.AppendAlloc(nil, 0, 0, 0, p9wl.ChanXRGB32, false,
		p9wl.Rect{MaxX: w, MaxY: h}, p9wl.Rect{MaxX: w, MaxY: h}, 0)); err != nil {
		t.Fatal(err)
	}
	if err := dev.Apply(stream); err != nil {
		t.Fatalf("decode through proxy: %v", err)
	}
	img := dev.Image(0)
	if img == nil {
		t.Fatal("no screen image")
	}
	var painted int
	for i := 0; i+4 <= len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			painted++
		}
	}
	if painted == 0 {
		t.Fatal("decoded screen is empty")
	}
	t.Logf("decoded %dx%d screen, %d/%d pixels painted, %d flushes",
		img.W, img.H, painted, img.W*img.H, dev.Flushes)
}
