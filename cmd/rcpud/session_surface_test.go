//go:build rcpud

package main

import (
	"bytes"
	"fmt"
	"log"
	"testing"
	"time"

	"github.com/knusbaum/go9p/proto"
)

func TestLogFileStreamsAppendedData(t *testing.T) {
	old := log.Writer()
	defer log.SetOutput(old)

	lm := NewLogManager()
	fsys, root := newWritableFS(t, "scott")
	root.AddChild(newLogFile("scott", "scott", lm))
	cl := serveFS(t, fsys, "scott")

	// Other tests share the global logger, so look for a unique marker rather
	// than assuming the first bytes are ours.
	marker := fmt.Sprintf("MARKER-%d\n", time.Now().UnixNano())
	go lm.Write([]byte(marker))

	f, err := cl.Open("log", proto.Oread)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}

	var got bytes.Buffer
	buf := make([]byte, 256)
	deadline := time.Now().Add(5 * time.Second)
	for !bytes.Contains(got.Bytes(), []byte(marker)) {
		if time.Now().After(deadline) {
			t.Fatalf("marker never appeared; log was %q", got.String())
		}
		n, err := f.ReadAt(buf, int64(got.Len()))
		if err != nil {
			t.Fatalf("read log: %v", err)
		}
		if n == 0 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		got.Write(buf[:n])
	}
}

func TestLogBufferIsBounded(t *testing.T) {
	old := log.Writer()
	defer log.SetOutput(old)

	lm := NewLogManager()
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	for i := 0; i < (logMax/(64<<10))+8; i++ {
		lm.Write(chunk)
	}
	lm.mu.Lock()
	n := lm.buf.Len()
	lm.mu.Unlock()
	if n > logMax {
		t.Fatalf("log buffer grew to %d bytes, limit %d", n, logMax)
	}
}

type countingFB struct {
	copies int
	data   []byte
}

func (c *countingFB) Copy() []byte {
	c.copies++
	return append([]byte(nil), c.data...)
}

func TestFramebufferSnapshotPerReadPass(t *testing.T) {
	src := &countingFB{data: []byte("0123456789abcdef")}
	f := &FBFile{fb: src, snaps: map[uint64][]byte{}}

	var got []byte
	for off := uint64(0); off < uint64(len(src.data)); off += 4 {
		b, err := f.Read(7, off, 4)
		if err != nil {
			t.Fatalf("read at %d: %v", off, err)
		}
		got = append(got, b...)
	}
	if string(got) != string(src.data) {
		t.Fatalf("read %q, want %q", got, src.data)
	}
	if src.copies != 1 {
		t.Fatalf("framebuffer copied %d times for one pass, want 1", src.copies)
	}

	// A new pass (offset 0) takes a fresh snapshot.
	if _, err := f.Read(7, 0, 4); err != nil {
		t.Fatal(err)
	}
	if src.copies != 2 {
		t.Fatalf("copies = %d after second pass, want 2", src.copies)
	}
}
