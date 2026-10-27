//go:build rcpud

package main

import (
	"fmt"
	"hash/fnv"
	"log"
	"path"
	"sync"

	"github.com/knusbaum/go9p/client"
	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// remoteDir and remoteFile expose a subtree of the client's namespace to the
// session filesystem. They are what lets the display service reach the
// client's /dev/draw through the one authenticated rcpu connection instead of
// opening its own.
//
// Children are looked up on demand, so devdraw's dynamic files (draw/new and
// the per-client draw/<id>/data) work without special cases.

// handleRegistry tracks the upstream files a proxy client has open so they can
// be released when that client dies. 9P fids are only unique per connection,
// so a per-file map alone cannot be cleaned up reliably; the graphics service
// owns one registry and empties it when the compositor exits.
type handleRegistry struct {
	mu   sync.Mutex
	open map[*client.File]struct{}
}

func newHandleRegistry() *handleRegistry {
	return &handleRegistry{open: make(map[*client.File]struct{})}
}

func (r *handleRegistry) add(f *client.File) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.open[f] = struct{}{}
	r.mu.Unlock()
}

func (r *handleRegistry) remove(f *client.File) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.open, f)
	r.mu.Unlock()
}

// closeAll releases every upstream handle. Used when a compositor exits.
func (r *handleRegistry) closeAll() {
	if r == nil {
		return
	}
	r.mu.Lock()
	files := make([]*client.File, 0, len(r.open))
	for f := range r.open {
		files = append(files, f)
	}
	r.open = make(map[*client.File]struct{})
	r.mu.Unlock()
	for _, f := range files {
		f.Close()
	}
}

type remoteDir struct {
	cl   *client.Client
	fsys *fs.FS
	path string
	base string // session path, for diagnostics
	reg  *handleRegistry
}

func newRemoteDir(cl *client.Client, fsys *fs.FS, remotePath, sessionName string, reg *handleRegistry) (*remoteDir, error) {
	st, err := cl.Stat(remotePath)
	if err != nil {
		return nil, err
	}
	if st.Mode&proto.DMDIR == 0 {
		return nil, fmt.Errorf("%s is not a directory", remotePath)
	}
	return &remoteDir{cl: cl, fsys: fsys, path: remotePath, base: sessionName, reg: reg}, nil
}

func remoteQid(p string, dir bool) proto.Qid {
	h := fnv.New64a()
	h.Write([]byte(p))
	q := proto.Qid{Uid: h.Sum64()}
	if dir {
		// Plan 9's QTDIR; go9p derives it as mode>>24.
		q.Qtype = 0x80
	}
	return q
}

func (d *remoteDir) Stat() proto.Stat {
	name := path.Base(d.path)
	st, err := d.cl.Stat(d.path)
	mode := uint32(0755 | proto.DMDIR)
	uid, gid := "none", "none"
	length := uint64(0)
	if err == nil {
		name = st.Name
		if name == "" {
			name = path.Base(d.path)
		}
		mode = st.Mode
		uid, gid = st.Uid, st.Gid
		length = st.Length
	}
	return proto.Stat{
		Name:   name,
		Uid:    uid,
		Gid:    gid,
		Mode:   mode,
		Muid:   uid,
		Mtime:  uint32(0),
		Length: length,
		Qid:    remoteQid(d.path, true),
	}
}

func (d *remoteDir) WriteStat(*proto.Stat) error { return fmt.Errorf("read-only") }
func (d *remoteDir) SetParent(fs.Dir)            {}
func (d *remoteDir) Parent() fs.Dir              { return nil }

func (d *remoteDir) Children() map[string]fs.FSNode {
	entries, err := d.cl.Readdir(d.path)
	if err != nil {
		return nil
	}
	out := make(map[string]fs.FSNode, len(entries))
	for i := range entries {
		st := &entries[i]
		name := st.Name
		if name == "" || name == "." || name == ".." {
			continue
		}
		child := path.Join(d.path, name)
		if st.Mode&proto.DMDIR != 0 {
			out[name] = &remoteDir{cl: d.cl, fsys: d.fsys, path: child, base: d.base, reg: d.reg}
		} else {
			out[name] = &remoteFile{cl: d.cl, fsys: d.fsys, path: child, stat: *st, reg: d.reg}
		}
	}
	return out
}

type remoteFile struct {
	cl   *client.Client
	fsys *fs.FS
	path string
	stat proto.Stat
	reg  *handleRegistry

	mu    sync.Mutex
	opens map[uint64]*client.File
}

func (f *remoteFile) Stat() proto.Stat {
	if st, err := f.cl.Stat(f.path); err == nil {
		st.Name = path.Base(f.path)
		return *st
	}
	return f.stat
}

func (f *remoteFile) WriteStat(*proto.Stat) error { return fmt.Errorf("read-only") }
func (f *remoteFile) SetParent(fs.Dir)            {}
func (f *remoteFile) Parent() fs.Dir              { return nil }

func (f *remoteFile) Open(fid uint64, mode proto.Mode) error {
	// Every open is forwarded: /dev/draw/new allocates a client per open.
	file, err := f.cl.Open(f.path, mode)
	if err != nil {
		return err
	}
	f.mu.Lock()
	if f.opens == nil {
		f.opens = make(map[uint64]*client.File)
	}
	f.opens[fid] = file
	f.mu.Unlock()
	f.reg.add(file)
	return nil
}

func (f *remoteFile) file(fid uint64) (*client.File, error) {
	f.mu.Lock()
	file := f.opens[fid]
	f.mu.Unlock()
	if file == nil {
		// Some 9P clients read without a separate open on degenerate files.
		var err error
		file, err = f.cl.Open(f.path, proto.Oread)
		if err != nil {
			return nil, fmt.Errorf("%s: not open", f.path)
		}
		f.mu.Lock()
		if f.opens == nil {
			f.opens = make(map[uint64]*client.File)
		}
		f.opens[fid] = file
		f.mu.Unlock()
		f.reg.add(file)
	}
	return file, nil
}

func (f *remoteFile) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	file, err := f.file(fid)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, count)
	n, rerr := file.ReadAt(buf, int64(offset))
	if n == 0 && rerr != nil {
		return nil, nil
	}
	return buf[:n], nil
}

func (f *remoteFile) Write(fid uint64, offset uint64, data []byte) (uint32, error) {
	file, err := f.file(fid)
	if err != nil {
		return 0, err
	}
	n, werr := file.WriteAt(data, int64(offset))
	return uint32(n), werr
}

func (f *remoteFile) Close(fid uint64) error {
	f.mu.Lock()
	file := f.opens[fid]
	delete(f.opens, fid)
	f.mu.Unlock()
	if file != nil {
		f.reg.remove(file)
		return file.Close()
	}
	return nil
}

// addRemoteDevices exposes the client's draw and input files at the session
// root, which is where the display service expects them (it is written
// against exportfs -r /dev).
func addRemoteDevices(cl *client.Client, nsFS *fs.FS, nsRoot *fs.StaticDir, user string) *handleRegistry {
	reg := newHandleRegistry()
	for _, name := range []string{"draw", "kbd", "mouse", "snarf", "wctl", "winname"} {
		// An rcpu client exports its whole namespace, so the device is
		// dev/draw; a p9wl-style export of /dev puts it at draw. Accept both
		// and always publish it at the session root, where the compositor
		// looks for it.
		remote := name
		st, err := cl.Stat(remote)
		if err != nil {
			if _, derr := cl.Stat("dev/" + name); derr == nil {
				remote = "dev/" + name
				st, err = cl.Stat(remote)
			}
		}
		if err != nil {
			log.Printf("graphics: client has no /dev/%s (%v)", name, err)
			continue
		}
		if st.Mode&proto.DMDIR != 0 {
			d, err := newRemoteDir(cl, nsFS, remote, name, reg)
			if err != nil {
				continue
			}
			nsRoot.AddChild(d)
			continue
		}
		nsRoot.AddChild(&remoteFile{cl: cl, fsys: nsFS, path: remote, stat: *st, reg: reg})
	}
	return reg
}
