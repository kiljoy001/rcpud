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
	stat proto.Stat
}

func newExecRequestFile(uid, gid string) *execRequestFile {
	return &execRequestFile{
		stat: proto.Stat{
			Name:  "request",
			Uid:   uid,
			Gid:   gid,
			Mode:  0666, // Read/Write
			Muid:  uid,
			Mtime: uint32(time.Now().Unix()),
			Atime: uint32(time.Now().Unix()),
			Qid:   proto.Qid{Qtype: 0, Vers: 0, Uid: 1},
		},
	}
}

func (f *execRequestFile) Stat() proto.Stat              { return f.stat }
func (f *execRequestFile) WriteStat(s *proto.Stat) error { return fmt.Errorf("read-only") }
func (f *execRequestFile) SetParent(p fs.Dir)            {}
func (f *execRequestFile) Parent() fs.Dir                { return nil }

func (f *execRequestFile) Open(fid uint64, mode proto.Mode) error { return nil }

func (f *execRequestFile) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	return nil, fmt.Errorf("permission denied (write-only)")
}

func (f *execRequestFile) Write(fid uint64, offset uint64, data []byte) (uint32, error) {
	args := strings.Split(string(data), "\x00")
	if len(args) == 0 {
		return 0, fmt.Errorf("empty request")
	}
	path := args[0]
	
	log.Printf("EXEC_REMOTE requested via 9P for: %s with args %v", path, args)
	
	// TODO: Send to 9front tunnel.

	return uint32(len(data)), nil
}

func (f *execRequestFile) Close(fid uint64) error { return nil }
