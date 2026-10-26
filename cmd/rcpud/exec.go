//go:build rcpud

package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/knusbaum/go9p/client"
	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// execCloneFile is /srv/exec/clone in the session namespace. It forwards each
// clone fid to the client's execfs: write the request, read the status.
//
// State is keyed by fid, so concurrent dispatchers never share a result.
type execCloneFile struct {
	*fs.BaseFile
	mgr *ExecRouter

	mu   sync.Mutex
	runs map[uint64]*cloneRun
}

type cloneRun struct {
	request []byte
	remote  *client.File
	status  []byte
	err     error
	sent    bool
	rl      sync.Mutex // serialises the blocking status read
}

func newExecCloneFile(uid, gid string, mgr *ExecRouter) *execCloneFile {
	return &execCloneFile{
		BaseFile: fs.NewBaseFile(&proto.Stat{
			Name:  "clone",
			Uid:   uid,
			Gid:   gid,
			Mode:  0666,
			Muid:  uid,
			Mtime: uint32(time.Now().Unix()),
			Atime: uint32(time.Now().Unix()),
			Qid:   proto.Qid{Qtype: 0, Vers: 0, Uid: 1},
		}),
		mgr:  mgr,
		runs: make(map[uint64]*cloneRun),
	}
}

func (f *execCloneFile) run(fid uint64) *cloneRun {
	r := f.runs[fid]
	if r == nil {
		r = &cloneRun{}
		f.runs[fid] = r
	}
	return r
}

func (f *execCloneFile) Open(fid uint64, mode proto.Mode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[fid] = &cloneRun{}
	return nil
}

func (f *execCloneFile) Write(fid uint64, offset uint64, data []byte) (uint32, error) {
	f.mu.Lock()
	r := f.run(fid)
	if r.sent {
		f.mu.Unlock()
		return uint32(len(data)), nil
	}
	r.request = append(r.request, data...)
	if !bytes.Contains(r.request, []byte("\n")) {
		f.mu.Unlock()
		return uint32(len(data)), nil
	}
	req := r.request
	r.request = nil
	f.mu.Unlock()

	// Dispatch outside the lock; staging may copy a large file.
	err := f.dispatch(r, req)
	if err != nil {
		f.mu.Lock()
		r.err = err
		r.sent = true
		f.mu.Unlock()
		return 0, err
	}
	f.mu.Lock()
	r.sent = true
	f.mu.Unlock()
	return uint32(len(data)), nil
}

func (f *execCloneFile) dispatch(r *cloneRun, req []byte) error {
	if f.mgr == nil {
		return fmt.Errorf("exec: no router")
	}
	line := req[:bytes.IndexByte(req, '\n')]
	prog, argv, err := decodeExecRequest(line)
	if err != nil {
		return err
	}
	remote, err := f.mgr.Stage(prog)
	if err != nil {
		log.Printf("[exec] stage %s: %v", prog, err)
		return err
	}
	cf, err := f.mgr.Clone()
	if err != nil {
		log.Printf("[exec] clone: %v", err)
		return err
	}
	if _, err := cf.Write(encodeExecRequest(remote, argv)); err != nil {
		cf.Close()
		return fmt.Errorf("exec: send request: %w", err)
	}
	f.mu.Lock()
	r.remote = cf
	f.mu.Unlock()
	log.Printf("[exec] %s %v -> %s", prog, argv, remote)
	return nil
}

func (f *execCloneFile) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	f.mu.Lock()
	r := f.runs[fid]
	if r == nil {
		f.mu.Unlock()
		return nil, fmt.Errorf("exec: read on unopened clone fid")
	}
	if r.err != nil {
		err := r.err
		f.mu.Unlock()
		return nil, err
	}
	if r.status != nil {
		out := r.status
		f.mu.Unlock()
		return sliceAt(out, offset, count)
	}
	if r.remote == nil {
		f.mu.Unlock()
		return nil, fmt.Errorf("exec: no request written on this fid")
	}
	f.mu.Unlock()

	// Blocks until the client's process exits. Serialise readers of the same
	// fid; go9p may dispatch them from different workers.
	r.rl.Lock()
	defer r.rl.Unlock()

	f.mu.Lock()
	if r.status == nil && r.err == nil {
		f.mu.Unlock()
		status, err := f.statusText(r)
		f.mu.Lock()
		if err != nil {
			r.err = err
		} else {
			r.status = status
		}
	}
	if r.err != nil {
		err := r.err
		f.mu.Unlock()
		return nil, err
	}
	out := r.status
	f.mu.Unlock()
	return sliceAt(out, offset, count)
}

// sliceAt serves a byte range of a completed status reply.
func sliceAt(out []byte, offset, count uint64) ([]byte, error) {
	if offset >= uint64(len(out)) {
		return nil, io.EOF
	}
	end := offset + count
	if end > uint64(len(out)) {
		end = uint64(len(out))
	}
	return out[offset:end], nil
}

func (f *execCloneFile) statusText(r *cloneRun) ([]byte, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 256)
	for buf.Len() < 64<<10 {
		n, err := r.remote.ReadAt(chunk, int64(buf.Len()))
		if n > 0 {
			buf.Write(chunk[:n])
			if bytes.IndexByte(buf.Bytes(), '\n') >= 0 {
				break
			}
		}
		if err != nil || n == 0 {
			break
		}
	}
	if buf.Len() == 0 {
		return nil, fmt.Errorf("exec: client returned no status")
	}
	return buf.Bytes(), nil
}

func (f *execCloneFile) Clunk(fid uint64) error {
	f.mu.Lock()
	r := f.runs[fid]
	delete(f.runs, fid)
	f.mu.Unlock()
	if r != nil && r.remote != nil {
		r.remote.Close()
	}
	return nil
}

func (f *execCloneFile) Close(fid uint64) error {
	return nil
}
