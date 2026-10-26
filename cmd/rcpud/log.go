//go:build rcpud

package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"sync"
	"time"

	"github.com/knusbaum/go9p/fs"
	"github.com/knusbaum/go9p/proto"
)

// LogManager captures rcpud logs and serves them via 9P.
type LogManager struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	wake    chan struct{}
	readers map[uint64]uint64
	rmu     sync.Mutex
}

func NewLogManager() *LogManager {
	lm := &LogManager{
		wake:    make(chan struct{}, 1),
		readers: make(map[uint64]uint64),
	}
	// Redirect global logger
	multi := io.MultiWriter(os.Stderr, lm)
	log.SetOutput(multi)
	return lm
}

// logMax keeps a long-lived daemon from growing without bound. When the
// buffer passes the limit the oldest half is dropped and readers restart at
// the beginning of what is left.
const logMax = 4 << 20

func (lm *LogManager) Write(p []byte) (n int, err error) {
	lm.mu.Lock()
	n, err = lm.buf.Write(p)
	if lm.buf.Len() > logMax {
		keep := append([]byte(nil), lm.buf.Bytes()[lm.buf.Len()-logMax/2:]...)
		lm.buf.Reset()
		lm.buf.Write(keep)
		lm.rmu.Lock()
		for fid := range lm.readers {
			lm.readers[fid] = 0
		}
		lm.rmu.Unlock()
	}
	lm.mu.Unlock()

	// Notify waiting readers
	select {
	case lm.wake <- struct{}{}:
	default:
	}
	return
}

// logFile represents the /log virtual file.
type logFile struct {
	*fs.BaseFile
	mgr *LogManager
}

func newLogFile(uid, gid string, mgr *LogManager) *logFile {
	return &logFile{
		BaseFile: fs.NewBaseFile(&proto.Stat{
			Name:  "log",
			Uid:   uid,
			Gid:   gid,
			Mode:  0444, // Read-only
			Muid:  uid,
			Mtime: uint32(time.Now().Unix()),
			Atime: uint32(time.Now().Unix()),
			Qid:   proto.Qid{Qtype: 0, Vers: 0, Uid: 2},
		}),
		mgr: mgr,
	}
}

func (f *logFile) Open(fid uint64, mode proto.Mode) error {
	f.mgr.rmu.Lock()
	f.mgr.readers[fid] = 0
	f.mgr.rmu.Unlock()
	return nil
}

func (f *logFile) Read(fid uint64, offset uint64, count uint64) ([]byte, error) {
	for {
		f.mgr.rmu.Lock()
		curOff := f.mgr.readers[fid]
		f.mgr.rmu.Unlock()

		f.mgr.mu.Lock()
		totalLen := uint64(f.mgr.buf.Len())
		if curOff < totalLen {
			avail := totalLen - curOff
			if avail > count {
				avail = count
			}
			data := make([]byte, avail)
			copy(data, f.mgr.buf.Bytes()[curOff:curOff+avail])
			f.mgr.mu.Unlock()

			f.mgr.rmu.Lock()
			f.mgr.readers[fid] = curOff + avail
			f.mgr.rmu.Unlock()
			return data, nil
		}
		f.mgr.mu.Unlock()

		// No new data, wait for wake or timeout
		select {
		case <-f.mgr.wake:
			continue
		case <-time.After(10 * time.Second):
			return nil, nil // Return empty to allow client to try again or timeout
		}
	}
}

func (f *logFile) Clunk(fid uint64) error {
	f.mgr.rmu.Lock()
	delete(f.mgr.readers, fid)
	f.mgr.rmu.Unlock()
	return nil
}
