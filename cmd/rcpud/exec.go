//go:build rcpud

package main

import (
	"fmt"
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

func (f *execRequestFile) Close(fid uint64) error { return nil }
