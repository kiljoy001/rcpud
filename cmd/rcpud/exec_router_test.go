//go:build rcpud

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/knusbaum/go9p"
	"github.com/knusbaum/go9p/client"
	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// --- test helpers -----------------------------------------------------------

// newWritableFS builds a go9p filesystem that supports create, like a real
// client namespace.
func newWritableFS(t *testing.T, user string) (*fs.FS, *fs.StaticDir) {
	t.Helper()
	f, root := fs.NewFS(user, user, 0755,
		fs.IgnorePermissions(),
		fs.WithCreateFile(fs.CreateStaticFile),
		fs.WithCreateDir(fs.CreateStaticDir),
	)
	return f, root
}

// serveFS returns a 9P client attached to fsys. A real socket is used rather
// than net.Pipe: the go9p client holds its lock across the write, so an
// unbuffered pipe deadlocks as soon as the server replies quickly.
func serveFS(t *testing.T, fsys *fs.FS, user string) *client.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "9p")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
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
		t.Fatalf("dial: %v", err)
	}
	cl, err := client.NewClient(conn, user, "")
	if err != nil {
		conn.Close()
		ln.Close()
		t.Fatalf("client: %v", err)
	}
	t.Cleanup(func() { conn.Close(); ln.Close() })
	return cl
}

// addDir creates a directory at /<path> in fsys.
func addDir(t *testing.T, fsys *fs.FS, root *fs.StaticDir, path string) *fs.StaticDir {
	t.Helper()
	cur := root
	for _, elem := range strings.Split(strings.Trim(path, "/"), "/") {
		next, ok := cur.Children()[elem].(*fs.StaticDir)
		if !ok {
			next = fs.NewStaticDir(fsys.NewStat(elem, "scott", "scott", 0755|proto.DMDIR))
			if err := cur.AddChild(next); err != nil {
				t.Fatalf("addDir %s: %v", path, err)
			}
		}
		cur = next
	}
	return cur
}

// --- fake client-side execfs ------------------------------------------------

type fakeExecReq struct {
	path    string
	argv    []string
	content []byte
}

// fakeClone is a stand-in for execfs in the client's namespace. It records
// every request and verifies that the staged file is visible on the client
// side, which is the whole point of staging.
type fakeClone struct {
	*fs.BaseFile
	root *fs.StaticDir
	code int

	mu      sync.Mutex
	pending map[uint64][]byte
	served  map[uint64][]byte
	reqs    []fakeExecReq
}

func newFakeClone(t *testing.T, fsys *fs.FS, root *fs.StaticDir, code int) *fakeClone {
	t.Helper()
	srv := &fakeClone{
		BaseFile: fs.NewBaseFile(fsys.NewStat("clone", "scott", "scott", 0666)),
		root:     root,
		code:     code,
		pending:  map[uint64][]byte{},
		served:   map[uint64][]byte{},
	}
	return srv
}

func (f *fakeClone) lookup(path string) []byte {
	cur := f.root
	var file *fs.StaticFile
	for _, elem := range strings.Split(strings.Trim(path, "/"), "/") {
		node := cur.Children()[elem]
		if node == nil {
			return nil
		}
		switch n := node.(type) {
		case *fs.StaticDir:
			cur = n
		case *fs.StaticFile:
			file = n
		}
	}
	if file == nil {
		return nil
	}
	return append([]byte(nil), file.Data...)
}

func (f *fakeClone) Write(fid uint64, offset uint64, data []byte) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending[fid] = append(f.pending[fid], data...)
	buf := f.pending[fid]
	i := bytes.IndexByte(buf, '\n')
	if i < 0 {
		return uint32(len(data)), nil
	}
	path, argv, err := decodeExecRequest(buf[:i])
	if err != nil {
		return 0, err
	}
	f.reqs = append(f.reqs, fakeExecReq{path: path, argv: argv, content: f.lookup(path)})
	f.served[fid] = []byte(fmt.Sprintf("exit %d\n", f.code))
	delete(f.pending, fid)
	return uint32(len(data)), nil
}

func (f *fakeClone) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.served[fid]
	if out == nil {
		return nil, fmt.Errorf("read before request")
	}
	if offset >= uint64(len(out)) {
		return nil, io.EOF
	}
	return out[offset:], nil
}

func (f *fakeClone) Clunk(fid uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pending, fid)
	delete(f.served, fid)
	return nil
}

func (f *fakeClone) requests() []fakeExecReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeExecReq(nil), f.reqs...)
}

// newClientNamespace builds a client namespace with /tmp and /srv/exec/clone.
func newClientNamespace(t *testing.T, code int) (*client.Client, *fakeClone) {
	t.Helper()
	fsys, root := newWritableFS(t, "scott")
	addDir(t, fsys, root, "tmp")
	execDir := addDir(t, fsys, root, "srv/exec")
	clone := newFakeClone(t, fsys, root, code)
	execDir.AddChild(clone)
	return serveFS(t, fsys, "scott"), clone
}

// --- tests ------------------------------------------------------------------

func TestExecRouterStagesAndRuns(t *testing.T) {
	cl, clone := newClientNamespace(t, 9)
	router := NewExecRouter(cl)

	prog := writeScript(t, "exit 9")
	code, err := router.Run(prog, []string{"prog", "alpha", "beta gamma"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if code != 9 {
		t.Fatalf("exit code = %d, want 9", code)
	}

	reqs := clone.requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	r := reqs[0]
	if !strings.HasPrefix(r.path, execStageDir+"/") {
		t.Errorf("staged path = %q, want under %s", r.path, execStageDir)
	}
	want := []string{"prog", "alpha", "beta gamma"}
	if fmt.Sprint(r.argv) != fmt.Sprint(want) {
		t.Errorf("argv = %q, want %q", r.argv, want)
	}
	if len(r.content) == 0 {
		t.Fatal("staged file is not visible in the client namespace")
	}
	local, err := os.ReadFile(prog)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.content, local) {
		t.Error("staged content differs from the local executable")
	}
}

func TestExecRouterStagesOnce(t *testing.T) {
	cl, clone := newClientNamespace(t, 0)
	router := NewExecRouter(cl)

	prog := writeScript(t, "exit 0")
	for i := 0; i < 3; i++ {
		if _, err := router.Run(prog, []string{"prog"}); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	reqs := clone.requests()
	if len(reqs) != 3 {
		t.Fatalf("got %d requests, want 3", len(reqs))
	}
	if reqs[0].path != reqs[1].path || reqs[1].path != reqs[2].path {
		t.Errorf("content-addressed staging reused %q, %q, %q", reqs[0].path, reqs[1].path, reqs[2].path)
	}
}

func TestExecRouterRejectsBadInput(t *testing.T) {
	cl, _ := newClientNamespace(t, 0)
	router := NewExecRouter(cl)

	if _, err := router.Run(filepath.Join(t.TempDir(), "missing"), []string{"x"}); err == nil {
		t.Fatal("expected an error for a missing file")
	}
	if _, err := router.Run(t.TempDir(), []string{"x"}); err == nil {
		t.Fatal("expected an error for a directory")
	}
}

func TestDecodeExecRequest(t *testing.T) {
	path, argv, err := decodeExecRequest([]byte("/x/prog\x00prog\x00a\x00b c\n"))
	if err != nil {
		t.Fatal(err)
	}
	if path != "/x/prog" {
		t.Errorf("path = %q", path)
	}
	if fmt.Sprint(argv) != "[prog a b c]" {
		t.Errorf("argv = %q", argv)
	}

	if _, _, err := decodeExecRequest([]byte("\n")); err == nil {
		t.Error("expected an error for an empty request")
	}
}

func TestParseExecStatus(t *testing.T) {
	tests := []struct {
		in      string
		code    int
		wantErr bool
	}{
		{"exit 0\n", 0, false},
		{"exit 42\n", 42, false},
		{"signal interrupt\n", 0, true},
		{"fail no such file\n", 0, true},
		{"", 0, true},
		{"garbage\n", 0, true},
	}
	for _, tt := range tests {
		code, err := parseExecStatus(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("parseExecStatus(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && code != tt.code {
			t.Errorf("parseExecStatus(%q) = %d, want %d", tt.in, code, tt.code)
		}
	}
}

func TestExecCloneFileClunkReleasesState(t *testing.T) {
	cl, _ := newClientNamespace(t, 3)
	router := NewExecRouter(cl)
	f := newExecCloneFile("scott", "scott", router)

	const fid = 11
	if err := f.Open(fid, proto.Owrite); err != nil {
		t.Fatal(err)
	}
	prog := writeScript(t, "exit 3")
	if _, err := f.Write(fid, 0, encodeExecRequest(prog, []string{"prog"})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(fid, 0, 64); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := f.Clunk(fid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(fid, 0, 64); err == nil {
		t.Fatal("expected an error reading a clunked fid")
	}
	// Clunk twice must not panic.
	if err := f.Clunk(fid); err != nil {
		t.Fatal(err)
	}
}
