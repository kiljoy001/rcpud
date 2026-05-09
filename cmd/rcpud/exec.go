//go:build rcpud

package main

import (
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// execRequestFile represents the /srv/exec/request virtual file.
type execRequestFile struct {
	*fs.BaseFile
	mgr *SmartExecManager
}

func newExecRequestFile(uid, gid string, mgr *SmartExecManager) *execRequestFile {
	return &execRequestFile{
		BaseFile: fs.NewBaseFile(&proto.Stat{
			Name:  "request",
			Uid:   uid,
			Gid:   gid,
			Mode:  0222, // Write-only
			Muid:  uid,
			Mtime: uint32(time.Now().Unix()),
			Atime: uint32(time.Now().Unix()),
			Qid:   proto.Qid{Qtype: 0, Vers: 0, Uid: 1},
		}),
		mgr: mgr,
	}
}

func (f *execRequestFile) Write(fid uint64, offset uint64, data []byte) (uint32, error) {
	args := strings.Split(string(data), "\x00")
	if len(args) == 0 {
		return 0, fmt.Errorf("empty request")
	}
	path := args[0]

	if f.mgr != nil {
		id := f.mgr.Submit(path, args[1:])
		log.Printf("[srv-exec] Submitted remote execution %s for %s", id, path)
	} else {
		log.Printf("[srv-exec] No manager available for %s", path)
	}

	return uint32(len(data)), nil
}

// execWaitFile represents /srv/exec/wait - it blocks until an ID is finished.
type execWaitFile struct {
	*fs.BaseFile
	mgr *SmartExecManager
}

func newExecWaitFile(uid, gid string, mgr *SmartExecManager) *execWaitFile {
	return &execWaitFile{
		BaseFile: fs.NewBaseFile(&proto.Stat{
			Name:  "wait",
			Uid:   uid,
			Gid:   gid,
			Mode:  0444, // Read-only
			Muid:  uid,
			Mtime: uint32(time.Now().Unix()),
			Atime: uint32(time.Now().Unix()),
			Qid:   proto.Qid{Qtype: 0, Vers: 0, Uid: 3},
		}),
		mgr: mgr,
	}
}

func (f *execWaitFile) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	// We expect the client to have written the ID to some context or we use the last one.
	// For the dispatcher stub, we'll just have it wait for the most recent submission
	// tied to this session.
	if f.mgr == nil {
		return nil, fmt.Errorf("no manager")
	}

	exitCode, err := f.mgr.WaitForLast()
	if err != nil {
		return nil, err
	}

	res := []byte(fmt.Sprintf("%d", exitCode))
	if offset >= uint64(len(res)) {
		return nil, io.EOF
	}
	return res[offset:], nil
}

func (f *execRequestFile) Close(fid uint64) error { return nil }
