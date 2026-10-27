//go:build rcpud

package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// mountDir wraps a real filesystem path as a 9P directory node.
type mountDir struct {
	stat proto.Stat
	root string
}

func newMountDir(path, name, uid, gid string) *mountDir {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	mode := uint32(fi.Mode().Perm()) | proto.DMDIR
	return &mountDir{
		stat: proto.Stat{
			Name:  name,
			Uid:   uid,
			Gid:   gid,
			Mode:  mode,
			Muid:  uid,
			Mtime: uint32(fi.ModTime().Unix()),
			Atime: uint32(time.Now().Unix()),
			Qid:   proto.Qid{Qtype: uint8(mode >> 24), Vers: 0, Uid: uint64(fi.ModTime().UnixNano())},
		},
		root: path,
	}
}

func (d *mountDir) Stat() proto.Stat              { return d.stat }
func (d *mountDir) WriteStat(s *proto.Stat) error { return fmt.Errorf("read-only") }
func (d *mountDir) SetParent(p fs.Dir)            {}
func (d *mountDir) Parent() fs.Dir                { return nil }

func (d *mountDir) Children() map[string]fs.FSNode {
	entries, err := os.ReadDir(d.root)
	if err != nil {
		return nil
	}
	m := make(map[string]fs.FSNode, len(entries))
	for _, e := range entries {
		fullPath := filepath.Join(d.root, e.Name())
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if e.IsDir() {
			m[e.Name()] = newMountDir(fullPath, fi.Name(), d.stat.Uid, d.stat.Gid)
		} else {
			m[e.Name()] = newMountFile(fullPath, fi, d.stat.Uid, d.stat.Gid)
		}
	}
	return m
}

// mountFile implements fs.File backed by a real file on disk.
type mountFile struct {
	stat proto.Stat
	path string

	mu    sync.Mutex
	opens map[uint64]*os.File
}

func newMountFile(path string, fi os.FileInfo, uid, gid string) *mountFile {
	return &mountFile{
		stat: proto.Stat{
			Name:   fi.Name(),
			Uid:    uid,
			Gid:    gid,
			Mode:   uint32(fi.Mode().Perm()),
			Muid:   uid,
			Mtime:  uint32(fi.ModTime().Unix()),
			Atime:  uint32(time.Now().Unix()),
			Length: uint64(fi.Size()),
			Qid:    proto.Qid{Qtype: uint8(fi.Mode().Perm() >> 24), Vers: 0, Uid: uint64(fi.ModTime().UnixNano())},
		},
		path:  path,
		opens: make(map[uint64]*os.File),
	}
}

func (f *mountFile) Stat() proto.Stat              { return f.stat }
func (f *mountFile) WriteStat(s *proto.Stat) error { return fmt.Errorf("read-only") }
func (f *mountFile) SetParent(p fs.Dir)            {}
func (f *mountFile) Parent() fs.Dir                { return nil }

func (f *mountFile) Open(fid uint64, mode proto.Mode) error {
	flags := os.O_RDONLY
	switch mode & 3 {
	case proto.Owrite:
		flags = os.O_WRONLY
	case proto.Ordwr:
		flags = os.O_RDWR
	}
	file, err := os.OpenFile(f.path, flags, 0)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.opens[fid] = file
	f.mu.Unlock()
	return nil
}

func (f *mountFile) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	f.mu.Lock()
	file := f.opens[fid]
	f.mu.Unlock()
	if file == nil {
		return nil, fmt.Errorf("file not open")
	}
	buf := make([]byte, count)
	n, err := file.ReadAt(buf, int64(offset))
	if n > 0 {
		return buf[:n], nil
	}
	if err != nil {
		return nil, err
	}
	return nil, nil
}

func (f *mountFile) Write(fid uint64, offset uint64, data []byte) (uint32, error) {
	f.mu.Lock()
	file := f.opens[fid]
	f.mu.Unlock()
	if file == nil {
		return 0, fmt.Errorf("file not open")
	}
	n, err := file.WriteAt(data, int64(offset))
	return uint32(n), err
}

func (f *mountFile) Close(fid uint64) error {
	f.mu.Lock()
	file := f.opens[fid]
	delete(f.opens, fid)
	f.mu.Unlock()
	if file != nil {
		return file.Close()
	}
	return nil
}

// addPlan9Port auto-mounts the plan9port installation into the rcpud namespace.
// Plan 9 tools (9c, 9l, rc, acme, etc.) become available in /usr/local/plan9/.
// If plan9port is not installed at the standard path, this is a no-op.
func addPlan9Port(root *fs.StaticDir, user string) {
	plan9Dir := os.Getenv("PLAN9")
	if plan9Dir == "" {
		plan9Dir = "/usr/local/plan9"
	}
	if fi, err := os.Stat(plan9Dir); err != nil || !fi.IsDir() {
		return
	}
	root.AddChild(newMountDir(plan9Dir, "plan9", user, user))
	log.Printf("plan9port auto-mounted from %s at /plan9", plan9Dir)

	// Also serve /usr/local/plan9/bin into the path for convenience
	binDir := filepath.Join(plan9Dir, "bin")
	if fi, err := os.Stat(binDir); err == nil && fi.IsDir() {
		root.AddChild(newMountDir(binDir, "bin", user, user))
		log.Printf("plan9port bin mounted at /bin")
	}
}
